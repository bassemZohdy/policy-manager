package verdict

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/service"
)

// The OpenID AuthZEN Authorization API 1.0 access evaluation adapter
// (FR-8.14, ADR-029). It is a mapping on top of the decision service
// (ADR-016): an AuthZEN request becomes the input of a configured policy,
// and the policy's answer becomes a boolean. spec/authzen.md says what
// the mapping keeps and what it loses.
const (
	InterfaceAuthZEN   = "authzen"
	authzenEvaluation  = "/access/v1/evaluation"
	authzenEvaluations = "/access/v1/evaluations"
)

type authzen struct {
	policy string            // answers when the resource type is not listed
	byType map[string]string // resource type -> policy
}

func newAuthzen(policy, policies string) *authzen {
	a := &authzen{policy: policy, byType: map[string]string{}}
	for _, entry := range strings.Split(policies, ",") {
		if k, v, ok := strings.Cut(entry, "="); ok {
			a.byType[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return a
}

func malformed(format string, a ...any) *service.Error {
	return &service.Error{Code: service.MalformedRequest, Message: fmt.Sprintf(format, a...)}
}

// The four members of an evaluation, and the member each must carry.
var authzenParts = []struct{ name, key string }{{"subject", "id"}, {"resource", "id"}, {"action", "name"}, {"context", ""}}

// evaluation checks one evaluation, with the members it does not carry
// taken from defaults, and returns it as the input of a policy.
func (a *authzen) evaluation(item, defaults map[string]any, where string) (map[string]any, *service.Error) {
	input := map[string]any{}
	for _, part := range authzenParts {
		v, ok := item[part.name]
		if !ok {
			v, ok = defaults[part.name]
		}
		if !ok {
			if part.name == "context" {
				continue
			}
			return nil, malformed("%s%s is required", where, part.name)
		}
		m, isObject := v.(map[string]any)
		if !isObject {
			return nil, malformed("%s%s must be an object", where, part.name)
		}
		if part.name != "context" {
			if part.name != "action" {
				if s, _ := m["type"].(string); s == "" {
					return nil, malformed("%s%s.type is required and must be a string", where, part.name)
				}
			}
			if s, _ := m[part.key].(string); s == "" {
				return nil, malformed("%s%s.%s is required and must be a string", where, part.name, part.key)
			}
			if p, has := m["properties"]; has {
				if _, isObject := p.(map[string]any); !isObject {
					return nil, malformed("%s%s.properties must be an object", where, part.name)
				}
			}
		}
		input[part.name] = m
	}
	return input, nil
}

// decide answers one evaluation. An evaluation that cannot be answered,
// for example because no policy is mapped to it, is an error and not a
// false: a wrong mapping must not look like a decision.
func (a *authzen) decide(r *Runtime, caller string, input map[string]any) (map[string]any, *service.Error) {
	resourceType, _ := input["resource"].(map[string]any)["type"].(string)
	policy, ok := a.byType[resourceType]
	if !ok {
		policy = a.policy
	}
	if policy == "" {
		r.requestError(InterfaceAuthZEN, service.PolicyNotFound)
		return nil, &service.Error{Code: service.PolicyNotFound, Message: fmt.Sprintf("no policy is mapped to the resource type '%s'", resourceType)}
	}
	d, perr := r.decideFull(InterfaceAuthZEN, caller, service.Request{Policy: policy, Input: input})
	if perr != nil {
		return nil, perr
	}
	out := d.Output
	ctx := map[string]any{"status": out.Status, "policy": out.Trace.Policy, "version": out.Trace.Version, "mode": out.Trace.Mode}
	if out.Status == core.Fired {
		ctx["outcome"] = out.Outcome
	}
	if out.Reason != "" {
		ctx["reason"] = out.Reason
	}
	if len(out.Obligations) > 0 {
		ctx["obligations"] = out.Obligations
	}
	// An advisory answer does not bind the caller, so it is never a no
	// (ADR-034): what the policy said is in the context.
	binding, advice, advisory := verdictOf(d)
	if advisory {
		ctx["advisory"], ctx["advice"] = true, advice
	}
	return map[string]any{"decision": binding, "context": ctx}, nil
}

// permits says whether an answer is a yes: the open decision of the
// policy's outcome type, or the value true. A default that allows is a
// yes like any other; no answer, a failure and an escalation never are.
func permits(p *core.Policy, out core.Output) bool {
	if out.Status != core.Fired {
		return false
	}
	if b, ok := out.Outcome.(bool); ok {
		return b
	}
	s, ok := out.Outcome.(string)
	if !ok || p == nil {
		return false
	}
	ot, _ := p.Doc["outcomeType"].(map[string]any)
	open, _ := ot["open"].(string)
	return open != "" && s == open
}

// serve answers the body of an evaluation or an evaluations request.
func (a *authzen) serve(r *Runtime, caller string, body []byte, many bool, maxItems int) (any, *service.Error) {
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		r.requestError(InterfaceAuthZEN, service.MalformedRequest)
		return nil, malformed("the request body is not valid JSON")
	}
	fail := func(e *service.Error) (any, *service.Error) {
		r.requestError(InterfaceAuthZEN, e.Code)
		return nil, e
	}
	top, ok := v.(map[string]any)
	if !ok {
		return fail(malformed("the request must be a JSON object"))
	}
	list, isBatch := top["evaluations"]
	if !many || !isBatch {
		// The evaluations endpoint without the evaluations member is one
		// evaluation, answered as the evaluation endpoint answers it.
		input, perr := a.evaluation(top, nil, "")
		if perr != nil {
			return fail(perr)
		}
		return a.decide(r, caller, input)
	}
	items, ok := list.([]any)
	if !ok || len(items) == 0 {
		return fail(malformed("evaluations must be a list with at least one entry"))
	}
	if maxItems > 0 && len(items) > maxItems {
		return fail(malformed("the request has %d evaluations, more than the limit of %d", len(items), maxItems))
	}
	semantic := "execute_all"
	if o, has := top["options"]; has {
		opts, isObject := o.(map[string]any)
		if !isObject {
			return fail(malformed("options must be an object"))
		}
		if s, has := opts["evaluations_semantic"]; has {
			semantic, _ = s.(string)
		}
	}
	if semantic != "execute_all" && semantic != "deny_on_first_deny" && semantic != "permit_on_first_permit" {
		return fail(malformed("options.evaluations_semantic must be execute_all, deny_on_first_deny or permit_on_first_permit"))
	}
	// Every entry is checked before any is evaluated, so a request is
	// answered whole or refused whole.
	inputs := make([]map[string]any, len(items))
	for i, it := range items {
		m, isObject := it.(map[string]any)
		if !isObject {
			return fail(malformed("evaluations[%d] must be an object", i))
		}
		input, perr := a.evaluation(m, top, fmt.Sprintf("evaluations[%d]: ", i))
		if perr != nil {
			return fail(perr)
		}
		inputs[i] = input
	}
	results := make([]map[string]any, 0, len(inputs))
	for _, input := range inputs {
		res, perr := a.decide(r, caller, input)
		if perr != nil {
			// One entry that cannot be answered is a no with the error
			// beside it; the others are still answered.
			res = map[string]any{"decision": false, "context": map[string]any{"error": perr}}
		}
		results = append(results, res)
		yes := res["decision"].(bool)
		if (semantic == "deny_on_first_deny" && !yes) || (semantic == "permit_on_first_permit" && yes) {
			break
		}
	}
	return map[string]any{"evaluations": results}, nil
}
