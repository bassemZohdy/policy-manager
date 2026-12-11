package operator_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/bassemZohdy/policy-manager/operator"
	"github.com/bassemZohdy/policy-manager/spec"
)

// apiServer is a stand-in for the Kubernetes API server, for one custom
// resource: it stores objects, validates them against the schema of the
// CRD, serves list (in pages) and watch, and takes merge patches of the
// status subresource. It is what the operator is tested against; what it
// leaves out of a real API server is listed in docs/kubernetes.md.
type apiServer struct {
	t      *testing.T
	srv    *httptest.Server
	schema *jsonschema.Schema

	mu       sync.Mutex
	token    string
	version  int
	objects  map[string]map[string]any // namespace/name
	log      []watchEvent              // every change, in order
	changed  chan struct{}             // closed and replaced on every change
	gone     bool                      // the next watch is told that its version is too old
	patches  int                       // status patches taken
	lists    int
	lastAuth string
}

type watchEvent struct {
	version int
	kind    string
	object  json.RawMessage
}

// crd reads the CRD manifest and returns it with the schema of its one
// version.
func crd(t *testing.T) (map[string]any, map[string]any) {
	t.Helper()
	raw, err := os.ReadFile("../deploy/kubernetes/crd.yaml")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := spec.Decode("crd.yaml", raw)
	if err != nil {
		t.Fatal(err)
	}
	manifest := doc.(map[string]any)
	versions := manifest["spec"].(map[string]any)["versions"].([]any)
	if len(versions) != 1 {
		t.Fatalf("the test knows one version of the CRD, there are %d", len(versions))
	}
	return manifest, versions[0].(map[string]any)["schema"].(map[string]any)["openAPIV3Schema"].(map[string]any)
}

func newAPIServer(t *testing.T) *apiServer {
	t.Helper()
	_, schema := crd(t)
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	if err := c.AddResource("urn:crd", schema); err != nil {
		t.Fatal(err)
	}
	compiled, err := c.Compile("urn:crd")
	if err != nil {
		t.Fatal(err)
	}
	a := &apiServer{t: t, schema: compiled, token: "service-account-token-1", objects: map[string]map[string]any{}, changed: make(chan struct{})}
	collection := "/apis/" + operator.Group + "/" + operator.Version
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+collection+"/policies", func(w http.ResponseWriter, r *http.Request) { a.listOrWatch(w, r, "") })
	mux.HandleFunc("GET "+collection+"/namespaces/{namespace}/policies", func(w http.ResponseWriter, r *http.Request) {
		a.listOrWatch(w, r, r.PathValue("namespace"))
	})
	mux.HandleFunc("PATCH "+collection+"/namespaces/{namespace}/policies/{name}/status", a.patchStatus)
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		want := "Bearer " + a.token
		a.lastAuth = r.Header.Get("Authorization")
		a.mu.Unlock()
		if r.Header.Get("Authorization") != want {
			a.fail(w, 401, "Unauthorized", "Unauthorized")
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *apiServer) fail(w http.ResponseWriter, code int, reason, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "apiVersion": "v1", "status": "Failure", "code": code, "reason": reason, "message": message})
}

// record stores a change. The caller holds the lock.
func (a *apiServer) record(kind string, object map[string]any) {
	a.version++
	object["metadata"].(map[string]any)["resourceVersion"] = strconv.Itoa(a.version)
	raw, err := json.Marshal(object)
	if err != nil {
		a.t.Fatal(err)
	}
	a.log = append(a.log, watchEvent{a.version, kind, raw})
	close(a.changed)
	a.changed = make(chan struct{})
}

func (a *apiServer) validate(object map[string]any) error {
	raw, _ := json.Marshal(object)
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		return err
	}
	return a.schema.Validate(v)
}

// apply is kubectl apply: it creates the object or replaces its spec. The
// generation counts changes of the spec. An object that the schema of the
// CRD does not admit is refused, as the API server would.
func (a *apiServer) apply(namespace, name string, specYAML string) error {
	a.t.Helper()
	doc, err := spec.Decode("spec.yaml", []byte(specYAML))
	if err != nil {
		a.t.Fatal(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	key := namespace + "/" + name
	old := a.objects[key]
	object := map[string]any{
		"apiVersion": operator.Group + "/" + operator.Version, "kind": "Policy",
		"metadata": map[string]any{"name": name, "namespace": namespace, "generation": 1, "uid": fmt.Sprintf("uid-%d", a.version+1),
			"creationTimestamp": time.Now().UTC().Add(time.Duration(len(a.log)) * time.Second).Format(time.RFC3339)},
		"spec": doc,
	}
	kind := "ADDED"
	if old != nil {
		kind = "MODIFIED"
		meta := old["metadata"].(map[string]any)
		object["metadata"] = map[string]any{"name": name, "namespace": namespace, "generation": meta["generation"].(int) + 1, "uid": meta["uid"], "creationTimestamp": meta["creationTimestamp"]}
		if st, ok := old["status"]; ok {
			object["status"] = st
		}
	}
	if err := a.validate(object); err != nil {
		return err
	}
	a.objects[key] = object
	a.record(kind, object)
	return nil
}

func (a *apiServer) delete(namespace, name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := namespace + "/" + name
	if object := a.objects[key]; object != nil {
		delete(a.objects, key)
		a.record("DELETED", object)
	}
}

// status returns the status of an object as the operator's type.
func (a *apiServer) status(namespace, name string) operator.Status {
	a.mu.Lock()
	defer a.mu.Unlock()
	var st operator.Status
	if object := a.objects[namespace+"/"+name]; object != nil {
		raw, _ := json.Marshal(object["status"])
		json.Unmarshal(raw, &st)
	}
	return st
}

func (a *apiServer) counts() (patches, lists int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.patches, a.lists
}

func (a *apiServer) listOrWatch(w http.ResponseWriter, r *http.Request, namespace string) {
	q := r.URL.Query()
	in := func(object json.RawMessage) bool {
		var o struct {
			Metadata struct{ Namespace string }
		}
		json.Unmarshal(object, &o)
		return namespace == "" || o.Metadata.Namespace == namespace
	}
	if q.Get("watch") == "" {
		a.mu.Lock()
		a.lists++
		var keys []string
		for key, object := range a.objects {
			if raw, _ := json.Marshal(object); in(raw) {
				keys = append(keys, key)
			}
		}
		// Pages of two, to make the client follow "continue".
		sortStrings(keys)
		start, _ := strconv.Atoi(q.Get("continue"))
		end := min(start+2, len(keys))
		items := []any{}
		for _, key := range keys[start:end] {
			items = append(items, a.objects[key])
		}
		meta := map[string]any{"resourceVersion": strconv.Itoa(a.version)}
		if end < len(keys) {
			meta["continue"] = strconv.Itoa(end)
		}
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"kind": "PolicyList", "apiVersion": operator.Group + "/" + operator.Version, "metadata": meta, "items": items})
		return
	}
	from, err := strconv.Atoi(q.Get("resourceVersion"))
	if err != nil {
		a.fail(w, 400, "BadRequest", "resourceVersion is not a number")
		return
	}
	a.mu.Lock()
	if a.gone {
		a.gone = false
		a.mu.Unlock()
		a.fail(w, 410, "Expired", "too old resource version")
		return
	}
	a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(200)
	flusher := w.(http.Flusher)
	flusher.Flush()
	enc := json.NewEncoder(w)
	sent := 0
	for {
		a.mu.Lock()
		pending := a.log[sent:]
		sent = len(a.log)
		changed := a.changed
		a.mu.Unlock()
		for _, e := range pending {
			if e.version > from && in(e.object) {
				enc.Encode(map[string]any{"type": e.kind, "object": e.object})
			}
		}
		flusher.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-changed:
		}
	}
}

func (a *apiServer) patchStatus(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Content-Type") != "application/merge-patch+json" {
		a.fail(w, 415, "UnsupportedMediaType", "the stand-in takes merge patches only")
		return
	}
	var patch map[string]any
	raw, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(raw, &patch); err != nil {
		a.fail(w, 400, "BadRequest", err.Error())
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	key := r.PathValue("namespace") + "/" + r.PathValue("name")
	object := a.objects[key]
	if object == nil {
		a.fail(w, 404, "NotFound", "policies \""+r.PathValue("name")+"\" not found")
		return
	}
	// The status subresource changes the status and nothing else.
	updated := map[string]any{}
	for k, v := range object {
		updated[k] = v
	}
	current, _ := object["status"].(map[string]any)
	updated["status"] = mergePatch(current, patch["status"])
	if st, ok := updated["status"].(map[string]any); ok && len(st) == 0 {
		delete(updated, "status")
	}
	if err := a.validate(updated); err != nil {
		a.fail(w, 422, "Invalid", err.Error())
		return
	}
	a.objects[key] = updated
	a.patches++
	a.record("MODIFIED", updated)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(updated)
}

// mergePatch is RFC 7386.
func mergePatch(target any, patch any) any {
	p, ok := patch.(map[string]any)
	if !ok {
		return patch
	}
	out := map[string]any{}
	if t, ok := target.(map[string]any); ok {
		for k, v := range t {
			out[k] = v
		}
	}
	for k, v := range p {
		if v == nil {
			delete(out, k)
			continue
		}
		out[k] = mergePatch(out[k], v)
	}
	return out
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

// syncWriter lets a test read a log that another goroutine writes.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}
