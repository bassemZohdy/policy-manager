package verdict

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/service"
)

// The guardrail webhook adapter (FR-6.5, ADR-034): one route an agent
// gateway calls before it passes on a prompt, an answer or a tool call.
// The request is the input of the policy mapped to its stage, and the
// answer is allow or block. spec/guardrail-webhook.md is the contract.
const (
	InterfaceGuardrail = "guardrail"
	guardrailCheck     = "/guardrail/v1/check"
)

type guardrail struct {
	policy  string            // answers when the stage is not listed
	byStage map[string]string // stage -> policy
}

func newGuardrail(policy, policies string) *guardrail {
	g := &guardrail{policy: policy, byStage: map[string]string{}}
	for _, entry := range strings.Split(policies, ",") {
		if k, v, ok := strings.Cut(entry, "="); ok {
			g.byStage[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return g
}

// serve answers the body of a check. A check that cannot be answered, for
// example because no policy is mapped to its stage, is an error and not an
// action: a gateway must not read a wrong mapping as allow.
func (g *guardrail) serve(r *Runtime, caller string, body []byte) (any, *service.Error) {
	fail := func(e *service.Error) (any, *service.Error) {
		r.requestError(InterfaceGuardrail, e.Code)
		return nil, e
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return fail(malformed("the request body is not valid JSON"))
	}
	input, ok := v.(map[string]any)
	if !ok {
		return fail(malformed("the request must be a JSON object"))
	}
	stage, _ := input["stage"].(string)
	if stage == "" {
		return fail(malformed("stage is required and must be a string, for example input, output or tool_call"))
	}
	policy, listed := g.byStage[stage]
	if !listed {
		policy = g.policy
	}
	if policy == "" {
		return fail(&service.Error{Code: service.PolicyNotFound, Message: fmt.Sprintf("no policy is mapped to the stage '%s'", stage)})
	}
	d, perr := r.decideFull(InterfaceGuardrail, caller, service.Request{Policy: policy, Input: input})
	if perr != nil {
		return nil, perr
	}
	out := d.Output
	action := func(yes bool) string {
		if yes {
			return "allow"
		}
		return "block"
	}
	binding, advice, advisory := verdictOf(d)
	decision := map[string]any{"status": out.Status, "policy": out.Trace.Policy, "version": out.Trace.Version, "mode": out.Trace.Mode}
	if out.Status == core.Fired {
		decision["outcome"] = out.Outcome
	}
	res := map[string]any{"action": action(binding), "decision": decision}
	told := res
	if advisory {
		// The policy's word is advice: it is passed on, and does not block.
		told = map[string]any{"action": action(advice)}
		res["advice"] = told
	}
	if out.Reason != "" {
		told["reason"] = out.Reason
	}
	if len(out.Obligations) > 0 {
		told["obligations"] = out.Obligations
	}
	return res, nil
}
