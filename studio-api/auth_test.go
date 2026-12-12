package studio

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/core/authn/authntest"
	"github.com/bassemZohdy/policy-manager/spec"
)

const oidcAudience = "policy-studio"

// newOIDCStudio runs a Studio in mode oidc against a test issuer.
func newOIDCStudio(t *testing.T, env ...string) (*authntest.Issuer, client) {
	t.Helper()
	iss := authntest.New(oidcAudience)
	t.Cleanup(iss.Close)
	_, c := newStudio(t, NewMemoryStore(), append([]string{
		"PM_STUDIO_AUTH_MODE=oidc", "PM_STUDIO_AUTH_OIDC_ISSUER=" + iss.URL, "PM_STUDIO_AUTH_OIDC_AUDIENCE=" + oidcAudience,
	}, env...)...)
	c.token = ""
	return iss, c
}

func (c client) as(iss *authntest.Issuer, user string, roles ...string) client {
	list := []any{}
	for _, r := range roles {
		list = append(list, r)
	}
	c.token = iss.Token(user, map[string]any{"roles": list})
	return c
}

type operation struct{ id, method, path, permission string }

// operations lists the management API from the contract.
func operations(t *testing.T) []operation {
	t.Helper()
	doc, err := spec.ReadDoc("studio-api.openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var out []operation
	for path, item := range doc.(map[string]any)["paths"].(map[string]any) {
		for method, raw := range item.(map[string]any) {
			op, ok := raw.(map[string]any)
			if !ok || op["operationId"] == nil {
				continue
			}
			perm, _ := op["x-permission"].(string)
			out = append(out, operation{op["operationId"].(string), strings.ToUpper(method), path, perm})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// FR-2.14: each role can do exactly what its row in spec/roles.yaml
// allows, checked for every operation of the contract. Being allowed is
// "not FORBIDDEN": what the operation then answers is the business of the
// other tests.
func TestRolesPerEndpoint(t *testing.T) {
	iss, c := newOIDCStudio(t)
	// The table under test, written out: a change to spec/roles.yaml has
	// to be made here too, on purpose.
	grants := map[string][]string{
		"viewer":    {"read"},
		"author":    {"read", "write"},
		"reviewer":  {"read", "audit", "review"},
		"publisher": {"read", "publish"},
		"admin":     {"read", "write", "publish", "audit", "review", "configure"},
	}
	if fmt.Sprint(roleTable) != fmt.Sprint(grants) {
		t.Fatalf("spec/roles.yaml is %v, this test expects %v", roleTable, grants)
	}
	callers := map[string][]string{"no role": {}, "unknown role": {"superuser"}, "author and publisher": {"author", "publisher"}}
	for role := range grants {
		callers[role] = []string{role}
	}
	checked := 0
	for _, op := range operations(t) {
		if op.permission == "" {
			continue
		}
		path := strings.NewReplacer("{id}", "role-test", "{version}", "1", "{review}", "1", "{environment}", "default", "{decision}", "none").Replace(op.path)
		var body any
		if op.method != "GET" && op.method != "DELETE" {
			body = map[string]any{}
		}
		for name, roles := range callers {
			allowed := false
			for _, r := range roles {
				allowed = allowed || slices.Contains(grants[r], op.permission)
			}
			status, m, _, raw := c.as(iss, "user-"+name, roles...).do(op.method, path, body)
			forbidden := status == http.StatusForbidden && code(m) == "FORBIDDEN"
			switch {
			case allowed && (forbidden || status == http.StatusUnauthorized):
				t.Errorf("%s (%s %s) needs %q: %s must be allowed, got %d %v", op.id, op.method, op.path, op.permission, name, status, m)
			case !allowed && !forbidden:
				t.Errorf("%s (%s %s) needs %q: %s must get 403 FORBIDDEN, got %d %v", op.id, op.method, op.path, op.permission, name, status, m)
			case !allowed:
				conforms(t, "403", spec.ErrorSchema, raw)
			}
			checked++
		}
		// Without credentials the answer is 401, whatever the permission.
		if status, m, _, _ := c.do(op.method, path, body); status != 401 || code(m) != "UNAUTHENTICATED" {
			t.Errorf("%s without credentials: %d %v", op.id, status, m)
		}
	}
	if checked < 23*len(callers) {
		t.Errorf("only %d checks ran; the contract lists at least 23 operations with a permission", checked)
	}
}

// The roles at work on one policy: separation of writing and publishing,
// and an audit log that names people.
func TestRolesInTheAuthoringLoop(t *testing.T) {
	iss, c := newOIDCStudio(t)
	author, publisher := c.as(iss, "dana", "author"), c.as(iss, "sam", "publisher")
	viewer, reviewer := c.as(iss, "vic", "viewer"), c.as(iss, "rae", "reviewer")
	doc := example(t, "guardrail-agent-tool.yaml")
	delete(doc, "version")

	if s, m, _, _ := publisher.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 403 {
		t.Fatalf("a publisher cannot create a policy: %d %v", s, m)
	}
	s, m, _, _ := author.do("POST", "/v1/policies", map[string]any{"document": doc})
	if s != 201 {
		t.Fatalf("an author creates a policy: %d %v", s, m)
	}
	rev := m["revision"]
	if s, m, _, _ := author.do("POST", "/v1/policies/agent-tool-guardrail/publish", map[string]any{"revision": rev}); s != 403 {
		t.Fatalf("an author cannot publish: %d %v", s, m)
	}
	if s, m, _, _ := viewer.do("GET", "/v1/policies/agent-tool-guardrail/draft", nil); s != 200 {
		t.Fatalf("a viewer reads the draft: %d %v", s, m)
	}
	if s, m, _, _ := publisher.do("POST", "/v1/policies/agent-tool-guardrail/publish", map[string]any{"revision": rev}); s != 201 {
		t.Fatalf("a publisher publishes: %d %v", s, m)
	}
	if s, _, _, _ := viewer.do("GET", "/v1/audit", nil); s != 403 {
		t.Errorf("a viewer cannot read the audit log: %d", s)
	}
	s, m, _, _ = reviewer.do("GET", "/v1/audit", nil)
	if s != 200 {
		t.Fatalf("a reviewer reads the audit log: %d %v", s, m)
	}
	who := map[string]string{}
	for _, e := range m["entries"].([]any) {
		entry := e.(map[string]any)
		who[entry["action"].(string)] = entry["actor"].(string)
	}
	if who["policy.create"] != "dana" || who["policy.publish"] != "sam" {
		t.Errorf("the audit log names who did what: %v", who)
	}
	// A refused request leaves no trace as a change.
	if len(m["entries"].([]any)) != 2 {
		t.Errorf("want 2 audit entries, got %d", len(m["entries"].([]any)))
	}

	// The session says who the caller is and what they may do.
	s, m, _, raw := author.do("GET", "/v1/session", nil)
	if s != 200 || m["actor"] != "dana" || fmt.Sprint(m["roles"]) != "[author]" || fmt.Sprint(m["permissions"]) != "[read write]" {
		t.Errorf("session of the author: %d %v", s, m)
	}
	conforms(t, "session", api+"Session", raw)
	if s, m, _, _ := c.as(iss, "nobody").do("GET", "/v1/session", nil); s != 200 || fmt.Sprint(m["roles"]) != "[]" || fmt.Sprint(m["permissions"]) != "[]" {
		t.Errorf("a user without roles has a session and no permissions: %d %v", s, m)
	}
}

func TestOIDCCredentials(t *testing.T) {
	iss, c := newOIDCStudio(t, "PM_STUDIO_AUTH_OIDC_ROLES_CLAIM=realm_access.roles", "PM_STUDIO_AUTH_OIDC_ACTOR_CLAIM=preferred_username")
	other := authntest.New(oidcAudience)
	defer other.Close()
	nested := map[string]any{"realm_access": map[string]any{"roles": []any{"viewer", "offline_access"}}}
	with := func(token string) client { c.token = token; return c }

	for name, token := range map[string]string{
		"the shared token": testToken,
		"expired":          iss.Token("u", map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}),
		"other audience":   iss.Token("u", map[string]any{"aud": "another-app"}),
		"other issuer":     other.Token("u", nil),
		"no subject":       iss.Token("", map[string]any{"sub": nil, "realm_access": nested["realm_access"]}),
	} {
		s, m, h, raw := with(token).do("GET", "/v1/policies", nil)
		if s != 401 || code(m) != "UNAUTHENTICATED" || h.Get("WWW-Authenticate") == "" {
			t.Errorf("%s: want 401, got %d %v", name, s, m)
		}
		conforms(t, "401", spec.ErrorSchema, raw)
	}

	// Roles from a nested claim, other values ignored; the actor from the
	// configured claim, or the subject when the token lacks it.
	s, m, _, _ := with(iss.Token("id-123", map[string]any{"realm_access": nested["realm_access"], "preferred_username": "dana"})).do("GET", "/v1/session", nil)
	if s != 200 || m["actor"] != "dana" || fmt.Sprint(m["roles"]) != "[viewer]" {
		t.Errorf("nested roles and named actor: %d %v", s, m)
	}
	if s, m, _, _ := with(iss.Token("id-123", nested)).do("GET", "/v1/session", nil); s != 200 || m["actor"] != "id-123" {
		t.Errorf("the subject is the fallback actor: %d %v", s, m)
	}
	// The top-level "roles" claim is not the configured one here.
	if s, m, _, _ := with(iss.Token("id-123", map[string]any{"roles": []any{"admin"}})).do("GET", "/v1/policies", nil); s != 403 {
		t.Errorf("roles are read only from the configured claim: %d %v", s, m)
	}
	// Health, the sign-in information and the UI stay public.
	c.token = ""
	if s, m, _, raw := c.do("GET", "/v1/auth", nil); s != 200 || m["mode"] != "oidc" || m["signIn"] != nil {
		t.Errorf("auth info without a client id: %d %v", s, m)
	} else {
		conforms(t, "auth info", api+"AuthInfo", raw)
	}
	if s, _, _, _ := c.do("GET", "/healthz", nil); s != 200 {
		t.Errorf("healthz: %d", s)
	}
}

func TestSharedTokenAndNoneActAsAdmin(t *testing.T) {
	_, c := newStudio(t, NewMemoryStore())
	if s, m, _, _ := c.do("GET", "/v1/session", nil); s != 200 || m["actor"] != "api-token" || fmt.Sprint(m["roles"]) != "[admin]" {
		t.Errorf("shared token: %d %v", s, m)
	}
	if s, m, _, _ := (client{t: t, h: c.h}).do("GET", "/v1/auth", nil); s != 200 || m["mode"] != "token" {
		t.Errorf("auth info: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/auth/token", map[string]any{"code": "c", "codeVerifier": "v", "redirectUri": "http://x/", "nonce": "n"}); s != 404 || code(m) != "ENDPOINT_DISABLED" {
		t.Errorf("code exchange without oidc: %d %v", s, m)
	}
	_, open := newStudio(t, NewMemoryStore(), "PM_STUDIO_AUTH_MODE=none")
	open.token = ""
	if s, m, _, _ := open.do("GET", "/v1/session", nil); s != 200 || m["actor"] != "anonymous" || fmt.Sprint(m["roles"]) != "[admin]" {
		t.Errorf("mode none: %d %v", s, m)
	}
	if s, m, _, _ := open.do("GET", "/v1/auth", nil); s != 200 || m["mode"] != "none" {
		t.Errorf("auth info: %d %v", s, m)
	}
}

// The sign-in of the UI: Studio redeems the authorization code with the
// PKCE verifier and hands back the ID token.
func TestSignInThroughStudio(t *testing.T) {
	iss, c := newOIDCStudio(t, "PM_STUDIO_AUTH_OIDC_CLIENT_ID="+oidcAudience)
	s, m, _, raw := c.do("GET", "/v1/auth", nil)
	signIn, _ := m["signIn"].(map[string]any)
	if s != 200 || signIn["authorizationEndpoint"] != iss.URL+"/authorize" || signIn["clientId"] != oidcAudience || signIn["scopes"] != "openid profile" {
		t.Fatalf("auth info: %d %v", s, m)
	}
	conforms(t, "auth info", api+"AuthInfo", raw)

	const verifier, redirect = "a-verifier-of-at-least-forty-three-characters-0123", "http://studio.test/"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	grant := func(code, nonce string) {
		iss.Grant(code, challenge, redirect, iss.Token("dana", map[string]any{"roles": []any{"author"}, "nonce": nonce}))
	}
	redeem := func(code, v, nonce string) (int, map[string]any, []byte) {
		s, m, _, raw := c.do("POST", "/v1/auth/token", map[string]any{"code": code, "codeVerifier": v, "redirectUri": redirect, "nonce": nonce})
		return s, m, raw
	}

	grant("code-1", "nonce-1")
	s, m, raw = redeem("code-1", verifier, "nonce-1")
	if s != 200 || m["actor"] != "dana" || fmt.Sprint(m["permissions"]) != "[read write]" || m["token"] == nil || m["expiresAt"] == nil {
		t.Fatalf("redeem: %d %v", s, m)
	}
	conforms(t, "session", api+"Session", raw)
	c.token = m["token"].(string)
	if s, _, _, _ := c.do("GET", "/v1/policies", nil); s != 200 {
		t.Errorf("the token from the sign-in opens the API: %d", s)
	}
	c.token = ""

	if s, m, _ := redeem("code-1", verifier, "nonce-1"); s != 401 {
		t.Errorf("a code works once: %d %v", s, m)
	}
	grant("code-2", "nonce-2")
	if s, m, _ := redeem("code-2", "another-verifier-another-verifier-another-verifier", "nonce-2"); s != 401 {
		t.Errorf("a stolen code is useless without the verifier: %d %v", s, m)
	}
	grant("code-3", "nonce-3")
	if s, m, _ := redeem("code-3", verifier, "nonce-of-another-sign-in"); s != 401 {
		t.Errorf("a token for another sign-in is refused: %d %v", s, m)
	}
	if s, m, _, _ := c.do("POST", "/v1/auth/token", map[string]any{"code": "x"}); s != 400 || code(m) != "MALFORMED_REQUEST" {
		t.Errorf("incomplete request: %d %v", s, m)
	}

	// The provider being away: no sign-in is offered, and nothing breaks.
	iss2, c2 := newOIDCStudio(t, "PM_STUDIO_AUTH_OIDC_CLIENT_ID="+oidcAudience)
	iss2.SetDown(true)
	if s, m, _, _ := c2.do("GET", "/v1/auth", nil); s != 200 || m["mode"] != "oidc" || m["signIn"] != nil {
		t.Errorf("auth info while the provider is down: %d %v", s, m)
	}
	s, m, _, _ = c2.as(iss2, "dana", "author").do("GET", "/v1/policies", nil)
	if msg, _ := m["error"].(map[string]any)["message"].(string); s != 401 || !strings.Contains(msg, "not available") || strings.Contains(msg, "127.0.0.1") {
		t.Errorf("a token that cannot be checked: %d %v", s, m)
	}
}
