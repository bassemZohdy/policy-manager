package verdict

import (
	"context"
	"net/http"
	"strings"

	corev3 "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	typev3 "github.com/envoyproxy/go-control-plane/envoy/type/v3"
	rpcstatus "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/service"
)

// The Envoy external authorization adapter (FR-6.5, FR-8.14, ADR-034):
// the gRPC service envoy.service.auth.v3.Authorization on the gRPC
// decision listener. A check request becomes the input of a policy, and
// the policy's answer becomes OK or denied. spec/ext-authz.md says what
// the mapping keeps and what it loses.
const (
	InterfaceExtAuthz = "ext_authz"
	// extAuthzPolicyKey is the context extension an Envoy route sets to
	// name the policy that answers for it.
	extAuthzPolicyKey = "policy"
	// extAuthzNamespace is where the decision is put in the dynamic
	// metadata of the response.
	extAuthzNamespace = "policy_manager"
)

// verdictOf reads an answer for an adapter that can only say yes or no
// (ADR-034). binding is what the adapter does. An advisory answer does not
// bind the caller, so it never blocks: binding is yes, and advice is what
// the policy said. A policy that only has a shadow version, a failure and
// an escalation are never a yes.
func verdictOf(d service.Decision) (binding, advice, advisory bool) {
	said := !d.NoVerdict && permits(d.Policy, d.Output)
	if !d.NoVerdict && d.Output.Trace.Mode == core.ModeAdvisory {
		return true, said, true
	}
	return said, said, false
}

type extAuthz struct {
	authv3.UnimplementedAuthorizationServer
	r      *Runtime
	policy string // answers when the route names none
}

// Check answers one request Envoy asks about. It always answers with a
// response: a request that cannot be evaluated is denied, with the reason
// (NFR-12). Whether Envoy lets requests through when this service cannot
// be reached at all is Envoy's failure_mode_allow.
func (a *extAuthz) Check(ctx context.Context, in *authv3.CheckRequest) (*authv3.CheckResponse, error) {
	attrs := in.GetAttributes()
	policy := attrs.GetContextExtensions()[extAuthzPolicyKey]
	if policy == "" {
		policy = a.policy
	}
	if policy == "" {
		a.r.requestError(InterfaceExtAuthz, service.PolicyNotFound)
		return extAuthzDenied(codes.NotFound, http.StatusForbidden, "no policy is mapped to this request: set the context extension 'policy' on the route, or verdict.interfaces.grpc.extAuthz.policy", nil), nil
	}
	d, perr := a.r.decideFull(InterfaceExtAuthz, callerOf(ctx), service.Request{Policy: policy, Input: extAuthzInput(attrs)})
	if perr != nil {
		code, status := codes.Unavailable, http.StatusServiceUnavailable
		if perr.Code == service.PolicyNotFound {
			code, status = codes.NotFound, http.StatusForbidden
		}
		return extAuthzDenied(code, status, perr.Message, nil), nil
	}
	out := d.Output
	binding, advice, advisory := verdictOf(d)
	fields := map[string]any{"policy": out.Trace.Policy, "version": float64(out.Trace.Version), "mode": out.Trace.Mode, "status": out.Status, "bundle": out.Trace.Bundle}
	if out.Status == core.Fired {
		fields["outcome"] = out.Outcome
	}
	if out.Reason != "" {
		fields["reason"] = out.Reason
	}
	if advisory {
		fields["advisory"], fields["advice"] = true, map[bool]string{true: "allow", false: "deny"}[advice]
	}
	// The metadata is for Envoy's access log and later filters. An outcome
	// that has no plain form there is left out, not a reason to deny.
	meta, err := structpb.NewStruct(map[string]any{extAuthzNamespace: fields})
	if err != nil {
		delete(fields, "outcome")
		meta, _ = structpb.NewStruct(map[string]any{extAuthzNamespace: fields})
	}
	if binding {
		return &authv3.CheckResponse{Status: &rpcstatus.Status{Code: int32(codes.OK)}, HttpResponse: &authv3.CheckResponse_OkResponse{OkResponse: &authv3.OkHttpResponse{}}, DynamicMetadata: meta}, nil
	}
	reason := out.Reason
	if reason == "" {
		reason = "The request is not allowed"
	}
	return extAuthzDenied(codes.PermissionDenied, http.StatusForbidden, reason, meta), nil
}

func extAuthzDenied(code codes.Code, status int, message string, meta *structpb.Struct) *authv3.CheckResponse {
	return &authv3.CheckResponse{
		Status: &rpcstatus.Status{Code: int32(code), Message: message},
		HttpResponse: &authv3.CheckResponse_DeniedResponse{DeniedResponse: &authv3.DeniedHttpResponse{
			Status:  &typev3.HttpStatus{Code: typev3.StatusCode(status)},
			Body:    message + "\n",
			Headers: []*corev3.HeaderValueOption{{Header: &corev3.HeaderValue{Key: "content-type", Value: "text/plain; charset=utf-8"}}},
		}},
		DynamicMetadata: meta,
	}
}

// extAuthzInput is the input of the policy: what Envoy says about the
// request, its source and its destination, as plain values.
func extAuthzInput(a *authv3.AttributeContext) map[string]any {
	h := a.GetRequest().GetHttp()
	headers := map[string]any{}
	for k, v := range h.GetHeaders() {
		headers[strings.ToLower(k)] = v
	}
	request := map[string]any{
		"id": h.GetId(), "method": h.GetMethod(), "path": h.GetPath(), "host": h.GetHost(), "scheme": h.GetScheme(),
		"query": h.GetQuery(), "protocol": h.GetProtocol(), "size": float64(h.GetSize()), "headers": headers,
	}
	if body := h.GetBody(); body != "" {
		request["body"] = body
	}
	extensions := map[string]any{}
	for k, v := range a.GetContextExtensions() {
		extensions[k] = v
	}
	return map[string]any{"request": request, "source": extAuthzPeer(a.GetSource()), "destination": extAuthzPeer(a.GetDestination()), "context": extensions}
}

func extAuthzPeer(p *authv3.AttributeContext_Peer) map[string]any {
	out := map[string]any{"principal": p.GetPrincipal(), "service": p.GetService()}
	if sa := p.GetAddress().GetSocketAddress(); sa != nil {
		out["address"], out["port"] = sa.GetAddress(), float64(sa.GetPortValue())
	}
	if c := p.GetCertificate(); c != "" {
		out["certificate"] = c
	}
	return out
}
