package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bassemZohdy/policy-manager/core/authn"
	"github.com/bassemZohdy/policy-manager/spec"
)

// Permissions of the management API (spec/roles.yaml).
const (
	PermRead    = "read"
	PermWrite   = "write"
	PermPublish = "publish"
	PermAudit   = "audit"
	// PermConfigure is for what shapes how others work: custom profiles.
	PermConfigure = "configure"
)

// RoleAdmin is what the shared token and mode none act as.
const RoleAdmin = "admin"

// roleTable is spec/roles.yaml: role -> its permissions.
var roleTable = func() map[string][]string {
	doc, err := spec.ReadDoc("roles.yaml")
	if err != nil {
		panic("spec/roles.yaml: " + err.Error())
	}
	out := map[string][]string{}
	for _, r := range doc.(map[string]any)["roles"].([]any) {
		m := r.(map[string]any)
		var perms []string
		for _, p := range m["permissions"].([]any) {
			perms = append(perms, p.(string))
		}
		out[m["id"].(string)] = perms
	}
	return out
}()

// Identity is who makes a request and what they may do. A role is either
// a role of spec/roles.yaml, which holds everywhere, or role@namespace,
// which holds for the policies of that namespace only (ADR-024).
type Identity struct {
	Actor string   `json:"actor"`
	Roles []string `json:"roles"`
}

// splitRole separates role@namespace. namespace is empty for a role that
// holds everywhere.
func splitRole(value string) (role, namespace string) {
	role, namespace, _ = strings.Cut(value, "@")
	return role, namespace
}

// Permissions lists what the identity may do everywhere, sorted.
func (i Identity) Permissions() []string {
	seen := map[string]bool{}
	for _, r := range i.Roles {
		if role, ns := splitRole(r); ns == "" {
			for _, p := range roleTable[role] {
				seen[p] = true
			}
		}
	}
	return sortedKeys(seen)
}

// NamespacePermissions lists what the identity may do in single
// namespaces on top of Permissions; nil when it has no such role.
func (i Identity) NamespacePermissions() map[string][]string {
	sets := map[string]map[string]bool{}
	for _, r := range i.Roles {
		if role, ns := splitRole(r); ns != "" {
			if sets[ns] == nil {
				sets[ns] = map[string]bool{}
			}
			for _, p := range roleTable[role] {
				sets[ns][p] = true
			}
		}
	}
	if len(sets) == 0 {
		return nil
	}
	out := map[string][]string{}
	for ns, set := range sets {
		out[ns] = sortedKeys(set)
	}
	return out
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Can reports whether one of the identity's roles holds the permission,
// everywhere or in some namespace. It gates an operation as a whole; an
// operation on one policy also needs CanIn for that policy's namespace.
func (i Identity) Can(permission string) bool {
	for _, r := range i.Roles {
		if role, _ := splitRole(r); slices.Contains(roleTable[role], permission) {
			return true
		}
	}
	return false
}

// CanIn reports whether the identity holds the permission for policies
// of the namespace. An empty namespace stands for the policies that
// belong to none, which only a role that holds everywhere reaches.
func (i Identity) CanIn(permission, namespace string) bool {
	for _, r := range i.Roles {
		role, ns := splitRole(r)
		if (ns == "" || ns == namespace) && slices.Contains(roleTable[role], permission) {
			return true
		}
	}
	return false
}

// CanEverywhere reports whether a role that is not limited to a namespace
// holds the permission.
func (i Identity) CanEverywhere(permission string) bool { return i.CanIn(permission, "") }

// knownRoles keeps the values that are Studio roles, alone or limited to
// a namespace as role@namespace, in a stable order and without repeats.
// Identity providers put many other things in a roles claim.
func knownRoles(values []string) []string {
	out := []string{}
	for _, v := range values {
		role, ns := splitRole(v)
		if _, ok := roleTable[role]; !ok || slices.Contains(out, v) {
			continue
		}
		if strings.Contains(v, "@") && !validID(ns) {
			continue
		}
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

// OIDC is the sign-in of mode oidc (FR-2.14, ADR-019): the API accepts
// tokens of one identity provider, and the UI gets its token through the
// authorization code flow with PKCE, with Studio redeeming the code so
// that the browser never talks to the provider's token endpoint.
type OIDC struct {
	Verifier     *authn.Verifier
	Issuer       string
	RolesClaim   string
	ActorClaim   string
	ClientID     string // empty: the UI cannot sign in
	ClientSecret string // only for providers that demand one from this client
	Scopes       string
	Client       *http.Client // nil: a client with a 10 s timeout
	Log          *slog.Logger // nil: nothing is logged

	mu        sync.Mutex
	endpoints *oidcEndpoints
	lastTry   time.Time
}

type oidcEndpoints struct {
	Issuer        string `json:"issuer"`
	Authorization string `json:"authorization_endpoint"`
	Token         string `json:"token_endpoint"`
}

func (o *OIDC) client() *http.Client {
	if o.Client != nil {
		return o.Client
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (o *OIDC) warn(msg string, err error) {
	if o.Log != nil {
		o.Log.Warn(msg, "error", err.Error())
	}
}

// identify checks a bearer token and reads the identity from its claims.
func (o *OIDC) identify(ctx context.Context, token string) (Identity, *Error) {
	claims, err := o.Verifier.Verify(ctx, token)
	if errors.Is(err, authn.ErrKeysUnavailable) {
		o.warn("sign-in is failing: the identity provider's keys cannot be fetched", err)
		return Identity{}, errf(CodeUnauth, "the token could not be checked: the identity provider's signing keys are not available; try again shortly")
	}
	if err != nil {
		return Identity{}, errf(CodeUnauth, "%s", err.Error())
	}
	actor := claims.String(o.ActorClaim)
	if actor == "" {
		actor = claims.Subject()
	}
	if actor == "" {
		// Every change is recorded with who made it; a token that names
		// nobody cannot be recorded.
		return Identity{}, errf(CodeUnauth, "the token names no subject")
	}
	return Identity{Actor: actor, Roles: knownRoles(claims.Strings(o.RolesClaim))}, nil
}

// discover reads the provider's endpoints, at most every ten seconds
// while it fails and once when it works.
func (o *OIDC) discover(ctx context.Context) (*oidcEndpoints, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.endpoints != nil {
		return o.endpoints, nil
	}
	if !o.lastTry.IsZero() && time.Since(o.lastTry) < 10*time.Second {
		return nil, errors.New("the identity provider was not reachable a moment ago")
	}
	o.lastTry = time.Now()
	req, err := http.NewRequestWithContext(context.WithoutCancel(ctx), http.MethodGet, strings.TrimSuffix(o.Issuer, "/")+"/.well-known/openid-configuration", nil)
	if err != nil {
		return nil, err
	}
	resp, err := o.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the discovery document answered %d", resp.StatusCode)
	}
	var e oidcEndpoints
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&e); err != nil {
		return nil, fmt.Errorf("the discovery document is not JSON: %v", err)
	}
	if e.Issuer != o.Issuer {
		return nil, fmt.Errorf("the discovery document names issuer %q, expected %q", e.Issuer, o.Issuer)
	}
	if e.Authorization == "" || e.Token == "" {
		return nil, errors.New("the discovery document lacks authorization_endpoint or token_endpoint")
	}
	o.endpoints = &e
	return o.endpoints, nil
}

// SignIn is what the UI needs to start a sign-in.
type SignIn struct {
	AuthorizationEndpoint string `json:"authorizationEndpoint"`
	ClientID              string `json:"clientId"`
	Scopes                string `json:"scopes"`
}

// signIn returns nil when the UI cannot sign in: no client id, or the
// provider cannot be reached.
func (o *OIDC) signIn(ctx context.Context) *SignIn {
	if o.ClientID == "" {
		return nil
	}
	e, err := o.discover(ctx)
	if err != nil {
		o.warn("sign-in through the UI is not available: the identity provider's discovery document cannot be read", err)
		return nil
	}
	return &SignIn{AuthorizationEndpoint: e.Authorization, ClientID: o.ClientID, Scopes: o.Scopes}
}

// Session is a signed-in user: the token to present and what it allows.
type Session struct {
	Token       string   `json:"token,omitempty"`
	ExpiresAt   string   `json:"expiresAt,omitempty"`
	Actor       string   `json:"actor"`
	Roles       []string `json:"roles"`
	Permissions []string `json:"permissions"`
	// NamespacePermissions: what the user may do in single namespaces on
	// top of Permissions, which hold everywhere.
	NamespacePermissions map[string][]string `json:"namespacePermissions,omitempty"`
}

func sessionOf(id Identity) Session {
	roles := id.Roles
	if roles == nil {
		roles = []string{}
	}
	return Session{Actor: id.Actor, Roles: roles, Permissions: id.Permissions(), NamespacePermissions: id.NamespacePermissions()}
}

// redeem exchanges an authorization code for the user's ID token.
func (o *OIDC) redeem(ctx context.Context, code, verifier, redirectURI, nonce string) (Session, *Error) {
	if o.ClientID == "" {
		return Session{}, errf(CodeDisabled, "sign-in through Studio is not configured (studio.auth.oidc.clientId)")
	}
	e, err := o.discover(ctx)
	if err != nil {
		o.warn("sign-in failed: the identity provider's discovery document cannot be read", err)
		return Session{}, errf(CodeUnauth, "the identity provider cannot be reached; try again shortly")
	}
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier},
		"redirect_uri": {redirectURI}, "client_id": {o.ClientID},
	}
	if o.ClientSecret != "" {
		form.Set("client_secret", o.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return Session{}, errf(CodeInternal, "the sign-in request could not be built")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := o.client().Do(req)
	if err != nil {
		o.warn("sign-in failed: the identity provider's token endpoint cannot be reached", err)
		return Session{}, errf(CodeUnauth, "the identity provider cannot be reached; try again shortly")
	}
	defer resp.Body.Close()
	var body struct {
		IDToken string `json:"id_token"`
		Error   string `json:"error"`
	}
	json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body)
	if resp.StatusCode != http.StatusOK || body.IDToken == "" {
		o.warn("sign-in refused by the identity provider", fmt.Errorf("status %d, error %q", resp.StatusCode, body.Error))
		return Session{}, errf(CodeUnauth, "the identity provider did not accept the sign-in; start again")
	}
	claims, err := o.Verifier.Verify(ctx, body.IDToken)
	if err != nil {
		o.warn("sign-in failed: the identity provider's token is not acceptable", err)
		return Session{}, errf(CodeUnauth, "the identity provider's token was not accepted: %s", err.Error())
	}
	if got, _ := claims["nonce"].(string); got != nonce {
		return Session{}, errf(CodeUnauth, "the sign-in answer does not belong to this sign-in; start again")
	}
	id, e2 := o.identify(ctx, body.IDToken)
	if e2 != nil {
		return Session{}, e2
	}
	s := sessionOf(id)
	s.Token = body.IDToken
	if exp := claims.Expiry(); !exp.IsZero() {
		s.ExpiresAt = exp.UTC().Format(time.RFC3339)
	}
	return s, nil
}
