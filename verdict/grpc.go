package verdict

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	authv3 "github.com/envoyproxy/go-control-plane/envoy/service/auth/v3"
	"google.golang.org/grpc/peer"
	"strings"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/service"
	pb "github.com/bassemZohdy/policy-manager/spec/decisionpb"
)

// ErrorDomain is the domain of the google.rpc.ErrorInfo detail that
// carries the error code of spec/error-model.yaml.
const ErrorDomain = "policy-manager"

var grpcCodes = map[string]codes.Code{
	"INVALID_ARGUMENT": codes.InvalidArgument, "UNAUTHENTICATED": codes.Unauthenticated, "NOT_FOUND": codes.NotFound,
	"RESOURCE_EXHAUSTED": codes.ResourceExhausted, "UNAVAILABLE": codes.Unavailable, "UNIMPLEMENTED": codes.Unimplemented,
	"DEADLINE_EXCEEDED": codes.DeadlineExceeded, "INTERNAL": codes.Internal, "PERMISSION_DENIED": codes.PermissionDenied,
	"ABORTED": codes.Aborted, "FAILED_PRECONDITION": codes.FailedPrecondition,
}

// grpcError maps an error of the one error model to a gRPC status.
func grpcError(e *service.Error) error {
	c, ok := grpcCodes[errorModel[e.Code].GRPC]
	if !ok {
		c = codes.Internal
	}
	st := status.New(c, e.Message)
	if with, err := st.WithDetails(&errdetails.ErrorInfo{Reason: e.Code, Domain: ErrorDomain}); err == nil {
		st = with
	}
	return st.Err()
}

type grpcAdapter struct {
	pb.UnimplementedDecisionServiceServer
	r        *Runtime
	batchOn  bool
	maxItems int
}

func (r *Runtime) newGRPCServer(tc *tls.Config, auth *authenticator) *grpc.Server {
	const prefix = "interfaces.grpc"
	timeout := r.cfg.Duration(prefix + ".requestTimeout")
	unary := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		var certs []*x509.Certificate
		if p, ok := peer.FromContext(ctx); ok {
			if info, ok := p.AuthInfo.(credentials.TLSInfo); ok {
				certs = verifiedLeaf(info.State)
			}
		}
		caller, err := auth.check(ctx, md.Get("authorization"), certs)
		if err != nil {
			if errors.Is(err, errKeysUnavailable) {
				r.log.Warn("authentication is failing", "interface", InterfaceGRPC, "error", err.Error())
				err = errKeysUnavailable
			}
			r.requestError(InterfaceGRPC, codeUnauthenticated)
			return nil, grpcError(&service.Error{Code: codeUnauthenticated, Message: err.Error()})
		}
		type result struct {
			v   any
			err error
		}
		res, ok := withTimeout(ctx, timeout, func() result {
			v, err := handler(context.WithValue(ctx, callerKey{}, caller), req)
			return result{v, err}
		})
		if !ok {
			r.requestError(InterfaceGRPC, codeTimeout)
			return nil, grpcError(&service.Error{Code: codeTimeout, Message: "the request did not finish within the request timeout"})
		}
		return res.v, res.err
	}
	opts := []grpc.ServerOption{
		grpc.MaxRecvMsgSize(int(r.cfg.Int(prefix + ".maxRequestBytes"))),
		grpc.UnaryInterceptor(unary),
		// An idle connection is closed, and one connection cannot open
		// streams without bound; a client reconnects on its next call.
		grpc.KeepaliveParams(keepalive.ServerParameters{MaxConnectionIdle: 15 * time.Minute}),
		grpc.MaxConcurrentStreams(1000),
	}
	if tc != nil {
		opts = append(opts, grpc.Creds(credentials.NewTLS(tc)))
	}
	srv := grpc.NewServer(opts...)
	pb.RegisterDecisionServiceServer(srv, &grpcAdapter{r: r, batchOn: r.cfg.Bool(prefix + ".endpoints.batch"), maxItems: int(r.cfg.Int("limits.maxBatchItems"))})
	// With the adapter off the service is not registered, and a call to
	// it is answered as any unknown service is (FR-8.14).
	if r.cfg.Bool(prefix + ".adapters.extAuthz") {
		authv3.RegisterAuthorizationServer(srv, &extAuthz{r: r, policy: r.cfg.String(prefix + ".extAuthz.policy")})
	}
	return srv
}

type callerKey struct{}

func callerOf(ctx context.Context) string {
	if s, ok := ctx.Value(callerKey{}).(string); ok {
		return s
	}
	return "anonymous"
}

// Decide adapts the protobuf envelope to the decision service. It holds
// no decision logic: the request becomes the plain value the service
// validates, exactly as a JSON body would.
func (a *grpcAdapter) Decide(ctx context.Context, in *pb.DecideRequest) (*pb.DecideResponse, error) {
	out, perr := a.r.decide(InterfaceGRPC, callerOf(ctx), func() (service.Request, *service.Error) {
		return service.RequestFromValue(requestValue(in))
	})
	if perr != nil {
		return nil, grpcError(perr)
	}
	resp, err := toProto(out)
	if err != nil {
		a.r.requestError(InterfaceGRPC, service.Internal)
		return nil, grpcError(&service.Error{Code: service.Internal, Message: "internal error"})
	}
	return resp, nil
}

// requestValue turns the typed request into the plain value the service
// validates.
func requestValue(in *pb.DecideRequest) map[string]any {
	v := map[string]any{"policy": in.GetPolicy()}
	if in.Version != nil {
		v["version"] = float64(in.GetVersion())
	}
	if in.Input != nil {
		v["input"] = in.Input.AsMap()
	}
	return v
}

// DecideBatch adapts the batch envelope. Like Decide it holds no decision
// logic: the entries go to the same service a JSON batch goes to.
func (a *grpcAdapter) DecideBatch(ctx context.Context, in *pb.DecideBatchRequest) (*pb.DecideBatchResponse, error) {
	if !a.batchOn {
		a.r.requestError(InterfaceGRPC, codeEndpointDisabled)
		return nil, grpcError(&service.Error{Code: codeEndpointDisabled, Message: "the batch method is switched off on this interface"})
	}
	results, perr := a.r.decideBatch(InterfaceGRPC, callerOf(ctx), func() ([]any, *service.Error) {
		items := make([]any, len(in.GetRequests()))
		for i, req := range in.GetRequests() {
			items[i] = requestValue(req)
		}
		return service.BatchFromValue(map[string]any{"requests": items}, a.maxItems)
	})
	if perr != nil {
		return nil, grpcError(perr)
	}
	resp := &pb.DecideBatchResponse{Results: make([]*pb.DecideResult, len(results))}
	for i, br := range results {
		if br.Err == nil {
			out, err := toProto(br.Output)
			if err == nil {
				resp.Results[i] = &pb.DecideResult{Result: &pb.DecideResult_Output{Output: out}}
				continue
			}
			a.r.requestError(InterfaceGRPC, service.Internal)
			br.Err = &service.Error{Code: service.Internal, Message: "internal error"}
		}
		resp.Results[i] = &pb.DecideResult{Result: &pb.DecideResult_Error{Error: &pb.DecideError{Code: br.Err.Code, Message: br.Err.Message}}}
	}
	return resp, nil
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func toProto(out core.Output) (*pb.DecideResponse, error) {
	resp := &pb.DecideResponse{Status: out.Status, Reason: optional(out.Reason)}
	if out.Status == core.Fired {
		v, err := structpb.NewValue(core.PlainJSON(out.Outcome))
		if err != nil {
			return nil, err
		}
		resp.Outcome = v
	}
	for _, o := range out.Obligations {
		s, err := structpb.NewStruct(core.PlainJSON(o).(map[string]any))
		if err != nil {
			return nil, err
		}
		resp.Obligations = append(resp.Obligations, s)
	}
	t := out.Trace
	resp.Trace = &pb.Trace{Policy: t.Policy, Version: int64(t.Version), Bundle: t.Bundle, Mode: t.Mode, DefaultApplied: t.DefaultApplied, OnIndeterminateApplied: t.OnIndeterminateApplied}
	resp.Trace.Evaluated = nodesToProto(t.Evaluated)
	if t.Indeterminate != nil {
		resp.Trace.Indeterminate = &pb.Indeterminate{Cause: t.Indeterminate.Cause, Rule: optional(t.Indeterminate.Rule), Message: optional(t.Indeterminate.Message)}
	}
	return resp, nil
}

func nodesToProto(nodes []core.TraceNode) []*pb.TraceNode {
	var out []*pb.TraceNode
	for _, n := range nodes {
		node := &pb.TraceNode{Rule: n.Rule, Status: n.Status, Skipped: n.Skipped, Error: optional(n.Error)}
		if n.Policy != "" { // a reference to another policy
			version := int64(n.Version)
			node.Policy, node.Version = &n.Policy, &version
			node.DefaultApplied, node.OnIndeterminateApplied = n.DefaultApplied, n.OnIndeterminateApplied
			node.Evaluated = nodesToProto(n.Evaluated)
		}
		if n.Evaluator != "" { // an evaluator leaf
			node.Evaluator, node.EvaluatorType = &n.Evaluator, &n.EvaluatorType
			node.Scores = n.Scores
		}
		out = append(out, node)
	}
	return out
}

func nodesFromProto(nodes []*pb.TraceNode) []any {
	out := []any{}
	for _, n := range nodes {
		node := map[string]any{"rule": n.GetRule(), "status": n.GetStatus()}
		if n.GetSkipped() {
			node["skipped"] = true
		}
		if n.Error != nil {
			node["error"] = n.GetError()
		}
		if n.Evaluator != nil {
			node["evaluator"], node["evaluatorType"] = n.GetEvaluator(), n.GetEvaluatorType()
			if len(n.GetScores()) > 0 {
				scores := map[string]any{}
				for label, score := range n.GetScores() {
					scores[label] = score
				}
				node["scores"] = scores
			}
		}
		if n.Policy != nil {
			node["policy"], node["version"] = n.GetPolicy(), float64(n.GetVersion())
			if n.GetDefaultApplied() {
				node["defaultApplied"] = true
			}
			if n.GetOnIndeterminateApplied() {
				node["onIndeterminateApplied"] = true
			}
			if len(n.GetEvaluated()) > 0 {
				node["evaluated"] = nodesFromProto(n.GetEvaluated())
			}
		}
		out = append(out, node)
	}
	return out
}

// OutputFromProto converts a gRPC response back to the JSON form of the
// output contract. Clients and the interface conformance test use it.
func OutputFromProto(resp *pb.DecideResponse) map[string]any {
	out := map[string]any{"status": resp.GetStatus(), "obligations": []any{}}
	if resp.Outcome != nil {
		out["outcome"] = resp.Outcome.AsInterface()
	}
	if resp.Reason != nil {
		out["reason"] = resp.GetReason()
	}
	obl := []any{}
	for _, o := range resp.Obligations {
		obl = append(obl, o.AsMap())
	}
	out["obligations"] = obl
	t := resp.GetTrace()
	ev := nodesFromProto(t.GetEvaluated())
	trace := map[string]any{
		"policy": t.GetPolicy(), "version": float64(t.GetVersion()), "bundle": t.GetBundle(), "mode": t.GetMode(),
		"defaultApplied": t.GetDefaultApplied(), "onIndeterminateApplied": t.GetOnIndeterminateApplied(), "evaluated": ev,
	}
	if i := t.GetIndeterminate(); i != nil {
		ind := map[string]any{"cause": i.GetCause()}
		if i.Rule != nil {
			ind["rule"] = i.GetRule()
		}
		if i.Message != nil {
			ind["message"] = i.GetMessage()
		}
		trace["indeterminate"] = ind
	}
	out["trace"] = trace
	return out
}

// ErrorCode extracts the error-model code from a gRPC error, or "".
func ErrorCode(err error) string {
	st, ok := status.FromError(err)
	if !ok {
		return ""
	}
	for _, d := range st.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok && info.Domain == ErrorDomain {
			return info.Reason
		}
	}
	// Produced by the gRPC library before the adapter is reached.
	if st.Code() == codes.ResourceExhausted && strings.Contains(st.Message(), "larger than max") {
		return codeTooLarge
	}
	return ""
}
