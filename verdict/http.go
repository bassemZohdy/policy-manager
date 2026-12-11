package verdict

import (
	"crypto/subtle"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/service"
	"github.com/bassemZohdy/policy-manager/spec"
)

// Error codes the adapters add to those of the service (spec/error-model.yaml).
const (
	codeUnauthenticated  = "UNAUTHENTICATED"
	codeTooLarge         = "REQUEST_TOO_LARGE"
	codeEndpointDisabled = "ENDPOINT_DISABLED"
	codeTimeout          = "TIMEOUT"
	codeNotFound         = "NOT_FOUND"
	codeMethodNotAllowed = "METHOD_NOT_ALLOWED"
)

// errorModel is spec/error-model.yaml: code -> HTTP status and gRPC code.
type mapping struct {
	HTTP int
	GRPC string
}

var errorModel = func() map[string]mapping {
	doc, err := spec.ReadDoc("error-model.yaml")
	if err != nil {
		panic("spec/error-model.yaml: " + err.Error())
	}
	out := map[string]mapping{}
	walk(doc, func(m map[string]any) {
		code, ok := m["code"].(string)
		if !ok {
			return
		}
		g, _ := m["grpc"].(string)
		out[code] = mapping{HTTP: intValue(m["http"]), GRPC: g}
	})
	return out
}()

func walk(v any, f func(map[string]any)) {
	switch x := v.(type) {
	case map[string]any:
		f(x)
		for k, c := range x {
			if m, ok := c.(map[string]any); ok {
				if _, has := m["code"]; !has {
					// Entries keyed by their code.
					if _, isEntry := m["http"]; isEntry {
						m["code"] = k
					}
				}
			}
			walk(c, f)
		}
	case []any:
		for _, c := range x {
			walk(c, f)
		}
	}
}

func intValue(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, e *service.Error) {
	status := errorModel[e.Code].HTTP
	if status == 0 {
		status = http.StatusInternalServerError
	}
	writeJSON(w, status, map[string]any{"error": e})
}

func bearerOK(header, key string) bool {
	const p = "Bearer "
	if len(header) < len(p) || !strings.EqualFold(header[:len(p)], p) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(header[len(p):]), []byte(key)) == 1
}

// decideHandler is the reference HTTP interface (spec/decision-api.openapi.yaml).
func (r *Runtime) decideHandler(auth *authenticator) http.Handler {
	const prefix = "interfaces.http"
	decideOn := r.cfg.Bool(prefix + ".endpoints.decide")
	batchOn := r.cfg.Bool(prefix + ".endpoints.batch")
	maxItems := int(r.cfg.Int("limits.maxBatchItems"))
	maxBytes := r.cfg.Int(prefix + ".maxRequestBytes")
	timeout := r.cfg.Duration(prefix + ".requestTimeout")
	fail := func(w http.ResponseWriter, code, msg string) {
		r.requestError(InterfaceHTTP, code)
		writeError(w, &service.Error{Code: code, Message: msg})
	}

	var az *authzen
	if r.cfg.Bool(prefix + ".adapters.authzen") {
		az = newAuthzen(r.cfg.String(prefix+".authzen.policy"), r.cfg.String(prefix+".authzen.policies"))
	}

	var gr *guardrail
	if r.cfg.Bool(prefix + ".adapters.guardrail") {
		gr = newGuardrail(r.cfg.String(prefix+".guardrail.policy"), r.cfg.String(prefix+".guardrail.policies"))
	}

	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		batch, adapter := false, false
		switch req.URL.Path {
		case guardrailCheck:
			if gr == nil {
				fail(w, codeNotFound, "no such route")
				return
			}
			adapter = true
		case authzenEvaluation, authzenEvaluations:
			// With the adapter off these are routes like any other that
			// does not exist (FR-8.14).
			if az == nil {
				fail(w, codeNotFound, "no such route")
				return
			}
			if req.URL.Path == authzenEvaluations && !batchOn {
				fail(w, codeEndpointDisabled, "the batch endpoint is switched off on this interface")
				return
			}
			adapter = true
		case "/v1/decide":
			if !decideOn {
				fail(w, codeEndpointDisabled, "the decide endpoint is switched off on this interface")
				return
			}
		case "/v1/decide/batch":
			if !batchOn {
				fail(w, codeEndpointDisabled, "the batch endpoint is switched off on this interface")
				return
			}
			batch = true
		default:
			fail(w, codeNotFound, "no such route")
			return
		}
		if req.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			fail(w, codeMethodNotAllowed, "use POST")
			return
		}
		var certs []*x509.Certificate
		if req.TLS != nil {
			certs = verifiedLeaf(*req.TLS)
		}
		caller, err := auth.check(req.Context(), req.Header.Values("Authorization"), certs)
		if err != nil {
			if errors.Is(err, errKeysUnavailable) {
				r.log.Warn("authentication is failing", "interface", InterfaceHTTP, "error", err.Error())
				err = errKeysUnavailable
			}
			w.Header().Set("WWW-Authenticate", `Bearer realm="verdict"`)
			fail(w, codeUnauthenticated, err.Error())
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxBytes))
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				fail(w, codeTooLarge, "the request body is larger than the limit of this interface")
				return
			}
			fail(w, service.MalformedRequest, "the request body could not be read")
			return
		}
		if adapter {
			if id := req.Header.Get("X-Request-ID"); id != "" {
				w.Header().Set("X-Request-ID", id)
			}
			type result struct {
				body any
				err  *service.Error
			}
			res, ok := withTimeout(req.Context(), timeout, func() result {
				if req.URL.Path == guardrailCheck {
					v, perr := gr.serve(r, caller, body)
					return result{v, perr}
				}
				v, perr := az.serve(r, caller, body, req.URL.Path == authzenEvaluations, maxItems)
				return result{v, perr}
			})
			switch {
			case !ok:
				fail(w, codeTimeout, "the request did not finish within the request timeout")
			case res.err != nil:
				writeError(w, res.err)
			default:
				writeJSON(w, http.StatusOK, res.body)
			}
			return
		}
		if batch {
			type result struct {
				results []service.BatchResult
				err     *service.Error
			}
			res, ok := withTimeout(req.Context(), timeout, func() result {
				results, perr := r.decideBatch(InterfaceHTTP, caller, func() ([]any, *service.Error) { return service.ParseBatch(body, maxItems) })
				return result{results, perr}
			})
			switch {
			case !ok:
				fail(w, codeTimeout, "the batch did not finish within the request timeout")
			case res.err != nil:
				writeError(w, res.err)
			default:
				out := make([]map[string]any, len(res.results))
				for i, br := range res.results {
					if br.Err != nil {
						out[i] = map[string]any{"error": br.Err}
					} else {
						out[i] = map[string]any{"output": br.Output}
					}
				}
				writeJSON(w, http.StatusOK, map[string]any{"results": out})
			}
			return
		}
		type result struct {
			out core.Output
			err *service.Error
		}
		res, ok := withTimeout(req.Context(), timeout, func() result {
			out, perr := r.decide(InterfaceHTTP, caller, func() (service.Request, *service.Error) { return service.ParseRequest(body) })
			return result{out, perr}
		})
		switch {
		case !ok:
			fail(w, codeTimeout, "the request did not finish within the request timeout")
		case res.err != nil:
			writeError(w, res.err)
		default:
			writeJSON(w, http.StatusOK, res.out)
		}
	})
}

// managementHandler is the operations interface: liveness, readiness and
// metrics on their own listener (FR-4.5, FR-8.7).
func (r *Runtime) managementHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		r.sync.mu.Lock()
		lastErr := r.sync.lastError
		r.sync.mu.Unlock()
		if b := r.svc.Bundle(); b != nil {
			body := map[string]any{"status": "ready", "bundle": b.Hash, "policies": b.Count()}
			if b.Sequence > 0 {
				body["sequence"] = b.Sequence
			}
			if lastErr != "" {
				body["lastSyncError"] = lastErr
			}
			writeJSON(w, http.StatusOK, body)
			return
		}
		body := map[string]any{"status": "not-ready", "reason": "no bundle loaded"}
		if lastErr != "" {
			body["lastSyncError"] = lastErr
		}
		writeJSON(w, http.StatusServiceUnavailable, body)
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		r.metrics.write(w)
	})
	return mux
}
