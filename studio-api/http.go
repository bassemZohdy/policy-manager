package studio

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bassemZohdy/policy-manager/core/sign"
	"github.com/bassemZohdy/policy-manager/spec"
)

// httpStatus is spec/error-model.yaml: code -> HTTP status.
var httpStatus = func() map[string]int {
	doc, err := spec.ReadDoc("error-model.yaml")
	if err != nil {
		panic("spec/error-model.yaml: " + err.Error())
	}
	out := map[string]int{}
	for _, e := range doc.(map[string]any)["errors"].([]any) {
		m := e.(map[string]any)
		switch n := m["http"].(type) {
		case int:
			out[m["code"].(string)] = n
		case int64:
			out[m["code"].(string)] = int(n)
		case float64:
			out[m["code"].(string)] = int(n)
		case json.Number:
			i, _ := n.Int64()
			out[m["code"].(string)] = int(i)
		}
	}
	return out
}()

// HandlerOptions are the interface switches and credentials (FR-8.10).
type HandlerOptions struct {
	API, UI, Bundles bool
	Token            string // mode token: the shared token
	OIDC             *OIDC  // mode oidc; nil with Token empty is mode none
	BundleKey        string // empty: the bundle endpoint is open
	// EnvironmentKeys are bundle keys that are each good for one
	// environment. An environment with keys of its own takes no other.
	EnvironmentKeys map[string][]string
	Signer          *sign.Signer // nil: bundles are served unsigned
	Push            *Notifier    // nil: the notification stream is switched off
	MaxRequestBytes int64
	UIFiles         fs.FS // the built UI; nil serves a notice instead
	Log             *slog.Logger
	// LocalOnly: the management API answers only requests addressed to a
	// loopback name. Set when nobody is authenticated and Studio listens
	// on loopback: a web page the user visits can otherwise point a name
	// of its own at 127.0.0.1 and use the API from the browser.
	LocalOnly bool
}

// crossSite reports a state-changing request that a browser sent on behalf
// of another site. A browser always says where such a request comes from.
func crossSite(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return false
	}
	if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	return err != nil || !strings.EqualFold(u.Host, r.Host)
}

func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, e *Error) {
	status := httpStatus[e.Code]
	if status == 0 {
		status = http.StatusInternalServerError
	}
	if e.Code == CodeUnauth {
		w.Header().Set("WWW-Authenticate", `Bearer realm="studio"`)
	}
	writeJSON(w, status, map[string]any{"error": e})
}

func bearerToken(header string) (string, bool) {
	const p = "Bearer "
	if len(header) <= len(p) || !strings.EqualFold(header[:len(p)], p) {
		return "", false
	}
	return strings.TrimSpace(header[len(p):]), true
}

type identityKey struct{}

func withIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, identityKey{}, id)
}

func identityOf(ctx context.Context) Identity {
	id, _ := ctx.Value(identityKey{}).(Identity)
	return id
}

func bearerOK(header, secret string) bool {
	const p = "Bearer "
	if len(header) < len(p) || !strings.EqualFold(header[:len(p)], p) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(header[len(p):]), []byte(secret)) == 1
}

// decodeBody reads a JSON request body into v. Unknown fields are an
// error, as the contract's additionalProperties: false says. An empty body
// is accepted when optional.
func decodeBody(w http.ResponseWriter, r *http.Request, max int64, optional bool, v any) *Error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, max))
	if err == nil && len(bytes.TrimSpace(body)) > 0 {
		// A page of another site can send a body without asking the
		// browser's permission only as a form or as plain text.
		if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
			return errf(CodeMalformed, "the request body must be sent with Content-Type: application/json")
		}
	}
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return errf(CodeTooLarge, "the request body is larger than %d bytes", max)
		}
		return errf(CodeMalformed, "the request body could not be read")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		if optional {
			return nil
		}
		return errf(CodeMalformed, "a JSON request body is required")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errf(CodeMalformed, "the request body does not match the request schema: %s", strings.TrimPrefix(err.Error(), "json: "))
	}
	if dec.More() {
		return errf(CodeMalformed, "the request body must be one JSON object")
	}
	return nil
}

type draftInput struct {
	Document json.RawMessage `json:"document"`
	Revision *int            `json:"revision"`
}

func (d draftInput) check() *Error {
	if len(d.Document) == 0 || d.Document[0] != '{' {
		return errf(CodeMalformed, "missing property 'document', or it is not an object")
	}
	if d.Revision != nil && *d.Revision < 0 {
		return errf(CodeMalformed, "revision must not be negative")
	}
	return nil
}

// Handler is the HTTP adapter of the Studio service: the management API,
// the bundle endpoint and the UI files, each behind its switch
// (spec/studio-api.openapi.yaml).
func Handler(s *Service, o HandlerOptions) http.Handler {
	mux := http.NewServeMux()
	fail := func(w http.ResponseWriter, e *Error) {
		if e.cause != nil && o.Log != nil {
			o.Log.Error("internal error", "error", e.cause.Error())
		}
		writeError(w, e)
	}

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})

	// bundleCaller checks the key of a request for the bundle, the
	// notification stream or a fleet report of the environment it names.
	// The environment is not validated yet: an unknown one is answered
	// after authentication, with the general key.
	bundleCaller := func(r *http.Request) bool {
		environment := r.URL.Query().Get("environment")
		if environment == "" {
			if envs := s.environments(); len(envs) == 1 {
				environment = envs[0]
			}
		}
		header := r.Header.Get("Authorization")
		if keys := o.EnvironmentKeys[environment]; len(keys) > 0 {
			ok := false
			for _, key := range keys {
				if bearerOK(header, key) {
					ok = true
				}
			}
			return ok
		}
		if o.BundleKey == "" && len(o.EnvironmentKeys) > 0 {
			// No environment, or one that does not exist: the holder of
			// any key may be told so, and nobody else.
			ok := false
			for _, keys := range o.EnvironmentKeys {
				for _, key := range keys {
					if bearerOK(header, key) {
						ok = true
					}
				}
			}
			return ok
		}
		return o.BundleKey == "" || bearerOK(header, o.BundleKey)
	}

	// The bundle endpoint has its own switch and its own key.
	mux.HandleFunc("GET /v1/bundles/latest", func(w http.ResponseWriter, r *http.Request) {
		if !o.Bundles {
			fail(w, errf(CodeDisabled, "the bundle endpoint is disabled"))
			return
		}
		if !bundleCaller(r) {
			fail(w, errf(CodeUnauth, "missing or invalid credentials"))
			return
		}
		environment, e := s.RuntimeEnvironment(r.URL.Query().Get("environment"))
		if e != nil {
			fail(w, e)
			return
		}
		// What the runtime says about itself is kept for the fleet view
		// (FR-2.12), also when there is no bundle for it yet.
		if id := r.Header.Get(HeaderInstance); id != "" {
			status := RuntimeStatus{ID: id, Environment: environment, Bundle: r.Header.Get(HeaderBundle), LastError: r.Header.Get(HeaderError), Push: r.Header.Get(HeaderPush)}
			status.StartedAt, _ = time.Parse(time.RFC3339, r.Header.Get(HeaderStarted))
			status.PollSeconds, _ = strconv.Atoi(r.Header.Get(HeaderInterval))
			s.RecordRuntime(r.Context(), status)
		}
		// During a rollout the instance gets the new bundle or the stable
		// one, by its place in the share (ADR-027).
		b, e := s.BundleFor(r.Context(), environment, r.Header.Get(HeaderInstance))
		if e != nil {
			fail(w, e)
			return
		}
		etag := `"` + b.Hash + `"`
		w.Header().Set("ETag", etag)
		for _, candidate := range strings.Split(r.Header.Get("If-None-Match"), ",") {
			if c := strings.TrimSpace(candidate); c == etag || c == "W/"+etag || c == "*" {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		if o.Signer != nil {
			// Signed when served (ADR-018): the current key always applies,
			// also to a bundle published before the key was configured.
			w.Header().Set(sign.Header, o.Signer.Sign(b.Raw))
		}
		w.Header().Set("X-Bundle-Hash", b.Hash)
		w.Header().Set("Content-Type", "application/vnd.policy-manager.bundle+gzip")
		w.Header().Set("Content-Length", strconv.Itoa(len(b.Raw)))
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(b.Raw)
	})

	// Decision records from runtimes (FR-5.4, ADR-026) arrive with the
	// key of the bundle endpoint, for the environment it names.
	mux.HandleFunc("POST /v1/decisions", func(w http.ResponseWriter, r *http.Request) {
		if !o.Bundles || !s.DecisionsEnabled {
			fail(w, errf(CodeDisabled, "the decision store is switched off (studio.decisions.enabled)"))
			return
		}
		if !bundleCaller(r) {
			fail(w, errf(CodeUnauth, "missing or invalid credentials"))
			return
		}
		environment, e := s.RuntimeEnvironment(r.URL.Query().Get("environment"))
		if e != nil {
			fail(w, e)
			return
		}
		var in struct {
			Records []json.RawMessage `json:"records"`
		}
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			fail(w, e)
			return
		}
		res, e := s.IngestDecisions(r.Context(), environment, r.Header.Get(HeaderInstance), in.Records)
		if e != nil {
			fail(w, e)
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	// The notification stream (FR-3.4, FR-8.13) belongs to the bundle
	// endpoint: the same switch and key, and its own switch on top. An
	// event says only that an environment has a new bundle, and which.
	mux.HandleFunc("GET /v1/bundles/events", func(w http.ResponseWriter, r *http.Request) {
		if !o.Bundles || o.Push == nil {
			fail(w, errf(CodeDisabled, "bundle-change notification is disabled (studio.distribution.push.sse.enabled)"))
			return
		}
		if !bundleCaller(r) {
			fail(w, errf(CodeUnauth, "missing or invalid credentials"))
			return
		}
		environment, e := s.RuntimeEnvironment(r.URL.Query().Get("environment"))
		if e != nil {
			fail(w, e)
			return
		}
		// Subscribe first, then read the current hash: a publish in
		// between is delivered twice and never missed.
		events, cancel, ok := o.Push.subscribe(environment)
		if !ok {
			w.Header().Set("Retry-After", "30")
			fail(w, errf(CodeOverloaded, "%d notification streams are open, which is the limit (studio.distribution.push.sse.maxStreams); keep polling", o.Push.Max))
			return
		}
		defer cancel()
		current := ""
		if err := s.Store.View(r.Context(), func(tx Tx) (err error) { current, err = tx.BundleHash(environment); return err }); err != nil {
			fail(w, internal(err))
			return
		}
		rc := http.NewResponseController(w)
		rc.SetWriteDeadline(time.Time{}) // the stream outlives the server's write timeout
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		send := func(hash string) error {
			data, _ := json.Marshal(map[string]string{"environment": environment, "hash": hash})
			if _, err := w.Write([]byte("event: bundle\ndata: " + string(data) + "\n\n")); err != nil {
				return err
			}
			return rc.Flush()
		}
		var err error
		if current != "" {
			err = send(current)
		} else {
			_, err = w.Write([]byte(": no bundle yet\n\n"))
			if err == nil {
				err = rc.Flush()
			}
		}
		keepAlive := time.NewTicker(o.Push.KeepAlive)
		defer keepAlive.Stop()
		for err == nil {
			select {
			case <-r.Context().Done():
				return
			case <-o.Push.closed:
				return
			case hash := <-events:
				again := strings.HasPrefix(hash, forced)
				if hash = strings.TrimPrefix(hash, forced); again || hash != current {
					current = hash
					err = send(hash)
				}
			case <-keepAlive.C:
				if _, err = w.Write([]byte(": keep-alive\n\n")); err == nil {
					err = rc.Flush()
				}
			}
		}
	})

	// identify says who is calling. The shared token and mode none act
	// as admin: they are for development and for automation on a trusted
	// network, and cannot tell people apart (ADR-019).
	identify := func(r *http.Request) (Identity, *Error) {
		switch {
		case o.OIDC != nil:
			token, ok := bearerToken(r.Header.Get("Authorization"))
			if !ok {
				return Identity{}, errf(CodeUnauth, "missing or invalid credentials")
			}
			return o.OIDC.identify(r.Context(), token)
		case o.Token != "":
			if !bearerOK(r.Header.Get("Authorization"), o.Token) {
				return Identity{}, errf(CodeUnauth, "missing or invalid credentials")
			}
			return Identity{Actor: "api-token", Roles: []string{RoleAdmin}}, nil
		}
		return Identity{Actor: "anonymous", Roles: []string{RoleAdmin}}, nil
	}
	// route registers one operation. permission is the one of
	// spec/roles.yaml the operation needs; "" needs a valid identity only,
	// and public skips authentication.
	route := func(pattern, permission string, public bool, h func(w http.ResponseWriter, r *http.Request) (int, any, *Error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if !o.API {
				fail(w, errf(CodeDisabled, "the management API is disabled"))
				return
			}
			if o.LocalOnly && !loopbackHost(r.Host) {
				fail(w, errf(CodeForbidden, "without authentication, Studio answers only requests addressed to localhost; this one was addressed to '%s'. Set studio.auth.mode to reach Studio under another name", r.Host))
				return
			}
			if crossSite(r) {
				fail(w, errf(CodeForbidden, "the request comes from another site"))
				return
			}
			if !public {
				id, e := identify(r)
				if e != nil {
					fail(w, e)
					return
				}
				if permission != "" && !id.Can(permission) {
					fail(w, errf(CodeForbidden, "this needs the permission '%s', which none of your roles has", permission))
					return
				}
				// A role limited to a namespace reaches the policies of
				// that namespace and nothing that is shared (ADR-024).
				if permission == PermConfigure && !id.CanEverywhere(permission) {
					fail(w, errf(CodeForbidden, "this needs the permission '%s' without a namespace limit; your roles hold it for single namespaces only", permission))
					return
				}
				if policy := r.PathValue("id"); policy != "" && strings.Contains(pattern, " /v1/policies/{id}") && validID(policy) && !id.CanEverywhere(permission) {
					ns, found, e := s.PolicyNamespace(r.Context(), policy)
					if e != nil {
						fail(w, e)
						return
					}
					if found && !id.CanIn(permission, ns) {
						fail(w, forbiddenIn(permission, ns))
						return
					}
				}
				r = r.WithContext(withIdentity(WithActor(r.Context(), id.Actor), id))
			}
			status, body, e := h(w, r)
			switch {
			case e != nil:
				fail(w, e)
			case body == nil:
				w.WriteHeader(status)
			default:
				writeJSON(w, status, body)
			}
		})
	}
	api := func(pattern, permission string, h func(w http.ResponseWriter, r *http.Request) (int, any, *Error)) {
		route(pattern, permission, false, h)
	}

	// How to sign in. Public: it is what a client reads before it has
	// credentials.
	route("GET /v1/auth", "", true, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		out := map[string]any{"mode": "none"}
		switch {
		case o.OIDC != nil:
			out["mode"] = "oidc"
			if si := o.OIDC.signIn(r.Context()); si != nil {
				out["signIn"] = si
			}
		case o.Token != "":
			out["mode"] = "token"
		}
		return 200, out, nil
	})
	route("POST /v1/auth/token", "", true, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		if o.OIDC == nil {
			return 0, nil, errf(CodeDisabled, "sign-in with an identity provider is not configured (studio.auth.mode)")
		}
		var in struct {
			Code         string `json:"code"`
			CodeVerifier string `json:"codeVerifier"`
			RedirectURI  string `json:"redirectUri"`
			Nonce        string `json:"nonce"`
		}
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			return 0, nil, e
		}
		if in.Code == "" || in.CodeVerifier == "" || in.RedirectURI == "" || in.Nonce == "" {
			return 0, nil, errf(CodeMalformed, "'code', 'codeVerifier', 'redirectUri' and 'nonce' are required")
		}
		s, e := o.OIDC.redeem(r.Context(), in.Code, in.CodeVerifier, in.RedirectURI, in.Nonce)
		if e != nil {
			return 0, nil, e
		}
		return 200, s, nil
	})
	api("GET /v1/session", "", func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		return 200, sessionOf(identityOf(r.Context())), nil
	})
	pathID := func(r *http.Request) (string, *Error) {
		id := r.PathValue("id")
		if !validID(id) {
			return "", errf(CodeNotFound, "policy '%s' does not exist", id)
		}
		return id, nil
	}

	api("GET /v1/policies", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		list, e := s.ListPolicies(r.Context(), r.URL.Query().Get("q"))
		if e != nil {
			return 0, nil, e
		}
		// Only what the caller may read, and only the namespace asked for.
		id, only := identityOf(r.Context()), r.URL.Query()["namespace"]
		visible := make([]PolicySummary, 0, len(list))
		for _, p := range list {
			if id.CanIn(PermRead, p.Namespace) && (len(only) == 0 || only[0] == p.Namespace) {
				visible = append(visible, p)
			}
		}
		return 200, map[string]any{"policies": visible}, nil
	})
	api("POST /v1/policies", PermWrite, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		var in draftInput
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			return 0, nil, e
		}
		if e := in.check(); e != nil {
			return 0, nil, e
		}
		if ns := namespaceOfDocument(in.Document); !identityOf(r.Context()).CanIn(PermWrite, ns) {
			return 0, nil, forbiddenIn(PermWrite, ns)
		}
		d, e := s.CreatePolicy(r.Context(), in.Document)
		return 201, d, e
	})
	api("GET /v1/policies/{id}", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		sum, e := s.GetPolicy(r.Context(), id)
		return 200, sum, e
	})
	api("GET /v1/policies/{id}/draft", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		d, e := s.GetDraft(r.Context(), id)
		return 200, d, e
	})
	api("PUT /v1/policies/{id}/draft", PermWrite, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		var in draftInput
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			return 0, nil, e
		}
		if e := in.check(); e != nil {
			return 0, nil, e
		}
		d, e := s.SaveDraft(r.Context(), id, in.Document, in.Revision)
		return 200, d, e
	})
	api("DELETE /v1/policies/{id}/draft", PermWrite, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		return 204, nil, s.DeleteDraft(r.Context(), id)
	})
	api("POST /v1/policies/{id}/publish", PermPublish, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		var in struct {
			Revision *int   `json:"revision"`
			Comment  string `json:"comment"`
		}
		if e := decodeBody(w, r, o.MaxRequestBytes, true, &in); e != nil {
			return 0, nil, e
		}
		if in.Revision != nil && *in.Revision < 1 {
			return 0, nil, errf(CodeMalformed, "revision must be at least 1")
		}
		out, e := s.RequestPublish(r.Context(), id, in.Revision, in.Comment)
		if e != nil {
			return 0, nil, e
		}
		if out.Review != nil {
			return 202, out.Review, nil // it waits for a review
		}
		return 201, out.Version, nil
	})
	api("GET /v1/policies/{id}/versions", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		vs, e := s.ListVersions(r.Context(), id)
		return 200, map[string]any{"versions": vs}, e
	})
	api("GET /v1/policies/{id}/versions/{version}", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		n, err := strconv.Atoi(r.PathValue("version"))
		if err != nil || n < 1 {
			return 0, nil, errf(CodeNotFound, "policy '%s' has no version %s", id, r.PathValue("version"))
		}
		v, e := s.GetVersion(r.Context(), id, n)
		return 200, v, e
	})
	api("GET /v1/policies/{id}/tests", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		t, e := s.GetTests(r.Context(), id)
		return 200, t, e
	})
	api("PUT /v1/policies/{id}/tests", PermWrite, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		var in json.RawMessage
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			return 0, nil, e
		}
		t, e := s.PutTests(r.Context(), id, in)
		return 200, t, e
	})
	api("POST /v1/policies/{id}/tests/run", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		rep, e := s.RunTests(r.Context(), id)
		return 200, rep, e
	})
	// What-if (FR-5.5): stored inputs replayed against a version, the
	// draft or a document. It reads request inputs, so it needs the
	// permission of the audit log.
	api("POST /v1/policies/{id}/replay", PermAudit, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		var in struct {
			Version     *int            `json:"version"`
			Draft       bool            `json:"draft"`
			Document    json.RawMessage `json:"document"`
			Environment string          `json:"environment"`
			From        *time.Time      `json:"from"`
			To          *time.Time      `json:"to"`
			Limit       *int            `json:"limit"`
		}
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			return 0, nil, e
		}
		req := ReplayRequest{Draft: in.Draft, Environment: in.Environment}
		targets := 0
		if in.Version != nil {
			if *in.Version < 1 {
				return 0, nil, errf(CodeMalformed, "'version' must be a positive integer")
			}
			req.Version = *in.Version
			targets++
		}
		if in.Draft {
			targets++
		}
		if len(in.Document) > 0 && string(in.Document) != "null" {
			if e := (draftInput{Document: in.Document}).check(); e != nil {
				return 0, nil, e
			}
			req.Document = in.Document
			targets++
		}
		if targets != 1 {
			return 0, nil, errf(CodeMalformed, "name exactly one thing to replay against: 'version', 'draft': true, or 'document'")
		}
		if in.From != nil {
			req.From = *in.From
		}
		if in.To != nil {
			req.To = *in.To
		}
		if in.Limit != nil {
			if *in.Limit < 1 || *in.Limit > MaxReplayLimit {
				return 0, nil, errf(CodeMalformed, "'limit' is an integer from 1 to %d", MaxReplayLimit)
			}
			req.Limit = *in.Limit
		}
		rep, e := s.Replay(r.Context(), id, req)
		return 200, rep, e
	})
	api("GET /v1/policies/{id}/diff", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		from, to := r.URL.Query().Get("from"), r.URL.Query().Get("to")
		if from == "" || to == "" {
			return 0, nil, errf(CodeMalformed, "the query parameters 'from' and 'to' are required: a version number or 'draft'")
		}
		d, e := s.Diff(r.Context(), id, from, to)
		return 200, d, e
	})
	api("POST /v1/policies/{id}/rollback", PermWrite, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		var in struct {
			Version  *int `json:"version"`
			Revision *int `json:"revision"`
		}
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			return 0, nil, e
		}
		if in.Version == nil || *in.Version < 1 {
			return 0, nil, errf(CodeMalformed, "missing property 'version', or it is not a positive integer")
		}
		d, e := s.Rollback(r.Context(), id, *in.Version, in.Revision)
		return 200, d, e
	})
	api("GET /v1/audit", PermAudit, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		q := r.URL.Query()
		id := q.Get("policy")
		if id != "" && !validID(id) {
			return 0, nil, errf(CodeMalformed, "'policy' is not a policy id")
		}
		num := func(name string) (int64, *Error) {
			if q.Get(name) == "" {
				return 0, nil
			}
			n, err := strconv.ParseInt(q.Get(name), 10, 64)
			if err != nil || n < 1 {
				return 0, errf(CodeMalformed, "'%s' must be a positive integer", name)
			}
			return n, nil
		}
		before, e := num("before")
		if e != nil {
			return 0, nil, e
		}
		limit, e := num("limit")
		if e != nil {
			return 0, nil, e
		}
		if limit > 500 {
			return 0, nil, errf(CodeMalformed, "'limit' is at most 500")
		}
		// The whole log is for those who may audit everywhere; a role
		// limited to a namespace reads the log of its policies.
		if caller := identityOf(r.Context()); !caller.CanEverywhere(PermAudit) {
			if id == "" {
				return 0, nil, errf(CodeForbidden, "your roles hold the permission 'audit' for single namespaces only: name a policy with ?policy=")
			}
			ns, found, e := s.PolicyNamespace(r.Context(), id)
			if e != nil {
				return 0, nil, e
			}
			if !found || !caller.CanIn(PermAudit, ns) {
				return 0, nil, forbiddenIn(PermAudit, ns)
			}
		}
		entries, e := s.ListAudit(r.Context(), id, before, int(limit))
		return 200, map[string]any{"entries": entries}, e
	})
	api("POST /v1/validate", PermRead, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		var in struct {
			Document json.RawMessage `json:"document"`
		}
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			return 0, nil, e
		}
		if e := (draftInput{Document: in.Document}).check(); e != nil {
			return 0, nil, e
		}
		v, e := s.Validate(r.Context(), in.Document)
		return 200, v, e
	})
	api("POST /v1/test-run", PermRead, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		var in struct {
			Document json.RawMessage `json:"document"`
			Input    *map[string]any `json:"input"`
		}
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			return 0, nil, e
		}
		if e := (draftInput{Document: in.Document}).check(); e != nil {
			return 0, nil, e
		}
		if in.Input == nil {
			return 0, nil, errf(CodeMalformed, "missing property 'input', or it is not an object")
		}
		out, e := s.TestRun(r.Context(), in.Document, *in.Input)
		return 200, map[string]any{"output": out}, e
	})
	api("GET /v1/profiles", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		list, e := s.ListProfiles(r.Context())
		return 200, map[string]any{"profiles": list}, e
	})
	profileID := func(r *http.Request) (string, *Error) {
		id := r.PathValue("id")
		if !validID(id) {
			return "", errf(CodeNotFound, "there is no custom profile '%s'", id)
		}
		return id, nil
	}
	api("PUT /v1/profiles/{id}", PermConfigure, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := profileID(r)
		if e != nil {
			return 0, nil, e
		}
		var in json.RawMessage
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			return 0, nil, e
		}
		p, e := s.PutProfile(r.Context(), id, in)
		return 200, p, e
	})
	api("DELETE /v1/profiles/{id}", PermConfigure, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := profileID(r)
		if e != nil {
			return 0, nil, e
		}
		return 204, nil, s.DeleteProfile(r.Context(), id)
	})
	// Shared outcome types (FR-1.9, ADR-028).
	api("GET /v1/outcome-types", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		list, e := s.ListOutcomeTypes(r.Context())
		return 200, map[string]any{"outcomeTypes": list}, e
	})
	api("PUT /v1/outcome-types/{id}", PermConfigure, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		name := r.PathValue("id")
		if !validID(name) {
			return 0, nil, errf(CodeMalformed, "the name of an outcome type is lower-case letters, digits and single hyphens, starting with a letter")
		}
		var in json.RawMessage
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			return 0, nil, e
		}
		t, e := s.PutOutcomeType(r.Context(), name, in)
		return 200, t, e
	})
	api("DELETE /v1/outcome-types/{id}", PermConfigure, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		name := r.PathValue("id")
		if !validID(name) {
			return 0, nil, errf(CodeNotFound, "there is no outcome type '%s'", name)
		}
		return 204, nil, s.DeleteOutcomeType(r.Context(), name)
	})
	api("GET /v1/namespaces", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		list, e := s.ListNamespaces(r.Context())
		return 200, map[string]any{"namespaces": list}, e
	})
	api("GET /v1/runtimes", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		runtimes, e := s.ListRuntimes(r.Context())
		if e != nil {
			return 0, nil, e
		}
		return http.StatusOK, map[string]any{"runtimes": runtimes}, nil
	})
	api("GET /v1/environments", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		list, e := s.ListEnvironments(r.Context())
		return 200, map[string]any{"environments": list}, e
	})
	api("POST /v1/policies/{id}/promote", PermPublish, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		var in struct {
			Version     *int   `json:"version"`
			Environment string `json:"environment"`
			Comment     string `json:"comment"`
		}
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			return 0, nil, e
		}
		if in.Version == nil || *in.Version < 1 || in.Environment == "" {
			return 0, nil, errf(CodeMalformed, "'version' (a positive integer) and 'environment' are required")
		}
		out, e := s.RequestPromote(r.Context(), id, *in.Version, in.Environment, in.Comment)
		if e != nil {
			return 0, nil, e
		}
		if out.Review != nil {
			return 202, out.Review, nil // it waits for a review
		}
		return 200, out.Promotion, nil
	})

	// Gradual rollout and rollback (FR-3.6, ADR-027). Both are about a
	// whole environment, so a role limited to a namespace cannot do them.
	environmentWide := func(r *http.Request) (string, *Error) {
		if !identityOf(r.Context()).CanEverywhere(PermPublish) {
			return "", errf(CodeForbidden, "this changes a whole environment and needs the permission '%s' without a namespace limit", PermPublish)
		}
		return r.PathValue("environment"), nil
	}
	api("POST /v1/environments/{environment}/rollout", PermPublish, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		environment, e := environmentWide(r)
		if e != nil {
			return 0, nil, e
		}
		var in struct {
			Share *int `json:"share"`
		}
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			return 0, nil, e
		}
		if in.Share == nil {
			return 0, nil, errf(CodeMalformed, "'share' (a percent from 1 to 100) is required")
		}
		out, e := s.RaiseRollout(r.Context(), environment, *in.Share)
		return 200, out, e
	})
	api("POST /v1/environments/{environment}/rollback", PermPublish, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		environment, e := environmentWide(r)
		if e != nil {
			return 0, nil, e
		}
		out, e := s.RollBackEnvironment(r.Context(), environment)
		return 200, out, e
	})

	// Reviews (FR-2.15, ADR-025). A review belongs to its policy's
	// namespace, and a role limited to a namespace reaches only those.
	reviewOf := func(r *http.Request, permission string) (*Review, *Error) {
		n, err := strconv.ParseInt(r.PathValue("review"), 10, 64)
		if err != nil || n < 1 {
			return nil, errf(CodeNotFound, "review '%s' does not exist", r.PathValue("review"))
		}
		rv, e := s.GetReview(r.Context(), n)
		if e != nil {
			return nil, e
		}
		if !identityOf(r.Context()).CanIn(permission, rv.Namespace) {
			return nil, forbiddenIn(permission, rv.Namespace)
		}
		return rv, nil
	}
	api("GET /v1/reviews", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		q := r.URL.Query()
		policy, status := q.Get("policy"), q.Get("status")
		if policy != "" && !validID(policy) {
			return 0, nil, errf(CodeMalformed, "'policy' is not a policy id")
		}
		if status != "" && !slices.Contains([]string{ReviewPending, ReviewApproved, ReviewRejected, ReviewWithdrawn, ReviewOutdated}, status) {
			return 0, nil, errf(CodeMalformed, "'status' is one of pending, approved, rejected, withdrawn, outdated")
		}
		list, e := s.ListReviews(r.Context(), policy, status, 200)
		if e != nil {
			return 0, nil, e
		}
		caller := identityOf(r.Context())
		visible := make([]Review, 0, len(list))
		for _, rv := range list {
			if caller.CanIn(PermRead, rv.Namespace) {
				visible = append(visible, rv)
			}
		}
		return 200, map[string]any{"reviews": visible, "required": s.ReviewRequiredAnywhere()}, nil
	})
	api("GET /v1/reviews/{review}", PermRead, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		rv, e := reviewOf(r, PermRead)
		return 200, rv, e
	})
	decision := func(w http.ResponseWriter, r *http.Request) (string, *Error) {
		var in struct {
			Reason string `json:"reason"`
		}
		if e := decodeBody(w, r, o.MaxRequestBytes, true, &in); e != nil {
			return "", e
		}
		return in.Reason, nil
	}
	api("POST /v1/reviews/{review}/approve", PermReview, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		rv, e := reviewOf(r, PermReview)
		if e != nil {
			return 0, nil, e
		}
		reason, e := decision(w, r)
		if e != nil {
			return 0, nil, e
		}
		out, e := s.ApproveReview(r.Context(), rv.ID, reason)
		return 200, out, e
	})
	api("POST /v1/reviews/{review}/reject", PermReview, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		rv, e := reviewOf(r, PermReview)
		if e != nil {
			return 0, nil, e
		}
		reason, e := decision(w, r)
		if e != nil {
			return 0, nil, e
		}
		out, e := s.RejectReview(r.Context(), rv.ID, reason)
		return 200, out, e
	})
	api("POST /v1/reviews/{review}/withdraw", PermPublish, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		rv, e := reviewOf(r, PermPublish)
		if e != nil {
			return 0, nil, e
		}
		out, e := s.WithdrawReview(r.Context(), rv.ID)
		return 200, out, e
	})

	// The decision explorer (FR-2.16, ADR-026). Records hold request
	// inputs, so they need the permission of the audit log, and a role
	// limited to a namespace reads the decisions of its policies.
	decisionsOf := func(r *http.Request, policy string) *Error {
		caller := identityOf(r.Context())
		if caller.CanEverywhere(PermAudit) {
			return nil
		}
		if policy == "" {
			return errf(CodeForbidden, "your roles hold the permission 'audit' for single namespaces only: name a policy with ?policy=")
		}
		ns, found, e := s.PolicyNamespace(r.Context(), policy)
		if e != nil {
			return e
		}
		if !found || !caller.CanIn(PermAudit, ns) {
			return forbiddenIn(PermAudit, ns)
		}
		return nil
	}
	api("GET /v1/decisions", PermAudit, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		q := r.URL.Query()
		f := DecisionFilter{Policy: q.Get("policy"), Environment: q.Get("environment"), Status: q.Get("status"), Outcome: q.Get("outcome"), Before: q.Get("before"), Limit: 100}
		if f.Policy != "" && !validID(f.Policy) {
			return 0, nil, errf(CodeMalformed, "'policy' is not a policy id")
		}
		if f.Before != "" && !decisionID.MatchString(f.Before) {
			return 0, nil, errf(CodeMalformed, "'before' is not the id of a decision")
		}
		switch v := q.Get("shadow"); v {
		case "":
		case "true", "false":
			shadow := v == "true"
			f.Shadow = &shadow
		default:
			return 0, nil, errf(CodeMalformed, "'shadow' is true or false")
		}
		switch v := q.Get("differs"); v {
		case "", "false":
		case "true":
			f.Differs = true
		default:
			return 0, nil, errf(CodeMalformed, "'differs' is true or false")
		}
		for name, at := range map[string]*time.Time{"from": &f.From, "to": &f.To} {
			if v := q.Get(name); v != "" {
				t, err := time.Parse(time.RFC3339, v)
				if err != nil {
					return 0, nil, errf(CodeMalformed, "'%s' must be a time in RFC 3339 form, for example 2026-12-11T08:00:00Z", name)
				}
				*at = t
			}
		}
		if v := q.Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > 500 {
				return 0, nil, errf(CodeMalformed, "'limit' is an integer from 1 to 500")
			}
			f.Limit = n
		}
		if e := decisionsOf(r, f.Policy); e != nil {
			return 0, nil, e
		}
		list, e := s.ListDecisions(r.Context(), f)
		if e != nil {
			return 0, nil, e
		}
		return 200, map[string]any{"decisions": list, "enabled": s.DecisionsEnabled, "retentionSeconds": int64(s.DecisionRetention / time.Second)}, nil
	})
	api("GET /v1/decisions/{decision}", PermAudit, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		d, e := s.GetDecision(r.Context(), r.PathValue("decision"))
		if e != nil {
			return 0, nil, e
		}
		if e := decisionsOf(r, d.Policy); e != nil {
			return 0, nil, e
		}
		return 200, d, nil
	})
	// Feedback analytics (FR-5.6, ADR-040). An override is a note on a
	// stored decision; whoever may read the decision may write the note.
	// None of these writes a policy.
	api("PUT /v1/decisions/{decision}/override", PermAudit, func(w http.ResponseWriter, r *http.Request) (int, any, *Error) {
		d, e := s.GetDecision(r.Context(), r.PathValue("decision"))
		if e != nil {
			return 0, nil, e
		}
		if e := decisionsOf(r, d.Policy); e != nil {
			return 0, nil, e
		}
		var in OverrideInput
		if e := decodeBody(w, r, o.MaxRequestBytes, false, &in); e != nil {
			return 0, nil, e
		}
		out, e := s.PutOverride(r.Context(), d.ID, in)
		return 200, out, e
	})
	api("DELETE /v1/decisions/{decision}/override", PermAudit, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		d, e := s.GetDecision(r.Context(), r.PathValue("decision"))
		if e != nil {
			return 0, nil, e
		}
		if e := decisionsOf(r, d.Policy); e != nil {
			return 0, nil, e
		}
		if e := s.DeleteOverride(r.Context(), d.ID); e != nil {
			return 0, nil, e
		}
		return 204, nil, nil
	})
	api("GET /v1/policies/{id}/analytics", PermAudit, func(_ http.ResponseWriter, r *http.Request) (int, any, *Error) {
		id, e := pathID(r)
		if e != nil {
			return 0, nil, e
		}
		q := r.URL.Query()
		req := AnalyticsRequest{Environment: q.Get("environment")}
		if v := q.Get("version"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return 0, nil, errf(CodeMalformed, "'version' must be a positive integer")
			}
			req.Version = n
		}
		for name, at := range map[string]*time.Time{"from": &req.From, "to": &req.To} {
			if v := q.Get(name); v != "" {
				t, err := time.Parse(time.RFC3339, v)
				if err != nil {
					return 0, nil, errf(CodeMalformed, "'%s' must be a time in RFC 3339 form, for example 2026-12-11T08:00:00Z", name)
				}
				*at = t
			}
		}
		if e := decisionsOf(r, id); e != nil {
			return 0, nil, e
		}
		out, e := s.Analyze(r.Context(), id, req)
		return 200, out, e
	})

	var files http.Handler
	if o.UI && o.UIFiles != nil {
		files = http.FileServerFS(o.UIFiles)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		isAPI := r.URL.Path == "/v1" || strings.HasPrefix(r.URL.Path, "/v1/")
		switch {
		case isAPI && !o.API:
			fail(w, errf(CodeDisabled, "the management API is disabled"))
		case isAPI:
			// A known path with another method, or an unknown path.
			for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
				if _, pattern := mux.Handler(&http.Request{Method: m, URL: r.URL, Host: r.Host}); pattern != "/" && pattern != "" {
					fail(w, errf(CodeMethod, "%s is not allowed on %s", r.Method, r.URL.Path))
					return
				}
			}
			fail(w, errf(CodeNotFound, "no such route"))
		case !o.UI:
			fail(w, errf(CodeDisabled, "the web UI is disabled"))
		case files == nil:
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, "The Studio UI is not built into this binary. Build it (studio-ui/README.md) or set studio.interfaces.ui.dir.\n")
		case r.Method != http.MethodGet && r.Method != http.MethodHead:
			fail(w, errf(CodeMethod, "%s is not allowed on %s", r.Method, r.URL.Path))
		default:
			// A single-page app: unknown paths without an extension get the page.
			if p := strings.TrimPrefix(path.Clean(r.URL.Path), "/"); p != "" {
				if _, err := fs.Stat(o.UIFiles, p); err != nil && path.Ext(p) == "" {
					r = r.Clone(r.Context())
					r.URL.Path = "/"
				}
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
			files.ServeHTTP(w, r)
		}
	})
	return mux
}

func forbiddenIn(permission, namespace string) *Error {
	if namespace == "" {
		return errf(CodeForbidden, "this needs the permission '%s' for policies without a namespace, which none of your roles has", permission)
	}
	return errf(CodeForbidden, "this needs the permission '%s' in namespace '%s', which none of your roles has", permission, namespace)
}
