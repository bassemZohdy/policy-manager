package evaluators

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/bassemZohdy/policy-manager/core/evaluator"
)

// opa asks an Open Policy Agent server through its Data API:
// POST {url}/v1/data/{params.path} with {"input": <the input>}.
//
// The answer {"result": R} is read like this:
//   - no result: the document is undefined, NOT_APPLICABLE;
//   - with params.outcomes, a map from R to an outcome: the outcome for R,
//     or NOT_APPLICABLE when R is not in the map. R is looked up as it is
//     when it is a string, and as its JSON text otherwise (true, false, 3);
//   - R is an object with an "outcome" member: that outcome, with its
//     "reason" and "obligations" when present;
//   - anything else: R is the outcome.
type opa struct{ *client }

func (o *opa) CheckParams(params map[string]any) error {
	if err := known(params, "path", "outcomes"); err != nil {
		return err
	}
	if _, err := pathParam(params, "path"); err != nil {
		return err
	}
	if v, ok := params["outcomes"]; ok {
		if _, ok := v.(map[string]any); !ok {
			return fmt.Errorf("params.outcomes must be a map from a result to an outcome")
		}
	}
	return nil
}

func (o *opa) Evaluate(ctx context.Context, req evaluator.Request) (evaluator.Result, error) {
	if err := o.CheckParams(req.Params); err != nil {
		return evaluator.Result{}, err
	}
	path, _ := pathParam(req.Params, "path")
	var out struct {
		Result json.RawMessage `json:"result"`
	}
	if err := o.post(ctx, o.base+"/v1/data/"+path, map[string]any{"input": req.Input}, &out); err != nil {
		return evaluator.Result{}, err
	}
	if len(out.Result) == 0 {
		return evaluator.Result{Status: evaluator.NotApplicable}, nil
	}
	result, err := decode(out.Result)
	if err != nil {
		return evaluator.Result{}, fmt.Errorf("the answer of the evaluator is not JSON")
	}
	if outcomes, ok := req.Params["outcomes"].(map[string]any); ok {
		key, isText := result.(string)
		if !isText {
			key = string(out.Result)
		}
		outcome, found := outcomes[key]
		if !found {
			return evaluator.Result{Status: evaluator.NotApplicable}, nil
		}
		return evaluator.Result{Status: evaluator.Fired, Outcome: outcome}, nil
	}
	if m, ok := result.(map[string]any); ok {
		if outcome, ok := m["outcome"]; ok {
			return structured(outcome, m["reason"], m["obligations"])
		}
	}
	return evaluator.Result{Status: evaluator.Fired, Outcome: result}, nil
}

func decode(raw json.RawMessage) (any, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	err := dec.Decode(&v)
	return v, err
}

// structured builds a FIRED result from parts an engine returned.
func structured(outcome, reason, obligations any) (evaluator.Result, error) {
	if outcome == nil {
		return evaluator.Result{Status: evaluator.NotApplicable}, nil
	}
	res := evaluator.Result{Status: evaluator.Fired, Outcome: outcome}
	if reason != nil {
		text, ok := reason.(string)
		if !ok {
			return evaluator.Result{}, fmt.Errorf("the reason the evaluator returned is not a text")
		}
		res.Reason = text
	}
	if obligations != nil {
		list, ok := obligations.([]any)
		if !ok {
			return evaluator.Result{}, fmt.Errorf("the obligations the evaluator returned are not a list")
		}
		for _, o := range list {
			m, ok := o.(map[string]any)
			if !ok {
				return evaluator.Result{}, fmt.Errorf("an obligation the evaluator returned is not an object")
			}
			res.Obligations = append(res.Obligations, m)
		}
	}
	return res, nil
}
