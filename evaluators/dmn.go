package evaluators

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/bassemZohdy/policy-manager/core/evaluator"
)

// dmn asks a DMN decision through the REST API of Camunda 7 and servers
// that offer the same call:
// POST {url}/decision-definition/key/{params.decision}/evaluate with
// {"variables": {<name>: {"value": <value>}}}, one variable for each
// member of the input. A member that is an object or a list is sent as
// JSON text with the type Json.
//
// The answer is a list with one entry for each rule that matched, each a
// map from an output name to {"value": V}:
//   - no entry: NOT_APPLICABLE;
//   - one entry: the outcome is the value of the output params.output; a
//     decision with one output needs no params.output. params.reason
//     names an output whose value is the reason;
//   - more than one entry: an error. A decision that is asked as a leaf
//     has a hit policy that gives one result.
type dmn struct{ *client }

func (d *dmn) CheckParams(params map[string]any) error {
	if err := known(params, "decision", "output", "reason"); err != nil {
		return err
	}
	if _, err := pathParam(params, "decision"); err != nil {
		return err
	}
	for _, key := range []string{"output", "reason"} {
		if v, ok := params[key]; ok {
			if text, ok := v.(string); !ok || text == "" {
				return fmt.Errorf("params.%s must be the name of an output", key)
			}
		}
	}
	return nil
}

func (d *dmn) Evaluate(ctx context.Context, req evaluator.Request) (evaluator.Result, error) {
	if err := d.CheckParams(req.Params); err != nil {
		return evaluator.Result{}, err
	}
	decision, _ := pathParam(req.Params, "decision")
	variables := map[string]any{}
	for name, v := range req.Input {
		switch v.(type) {
		case map[string]any, []any:
			text, err := json.Marshal(v)
			if err != nil {
				return evaluator.Result{}, err
			}
			variables[name] = map[string]any{"value": string(text), "type": "Json"}
		default:
			variables[name] = map[string]any{"value": v}
		}
	}
	var rows []map[string]struct {
		Value any `json:"value"`
	}
	if err := d.post(ctx, d.base+"/decision-definition/key/"+decision+"/evaluate", map[string]any{"variables": variables}, &rows); err != nil {
		return evaluator.Result{}, err
	}
	switch {
	case len(rows) == 0:
		return evaluator.Result{Status: evaluator.NotApplicable}, nil
	case len(rows) > 1:
		return evaluator.Result{}, fmt.Errorf("the decision returned %d results; a leaf needs one", len(rows))
	}
	row := rows[0]
	reasonName, _ := req.Params["reason"].(string)
	output, _ := req.Params["output"].(string)
	if output == "" {
		var names []string
		for name := range row {
			if name != reasonName {
				names = append(names, name)
			}
		}
		if len(names) != 1 {
			sort.Strings(names)
			return evaluator.Result{}, fmt.Errorf("the decision has the outputs %v; params.output must name one", names)
		}
		output = names[0]
	}
	out, ok := row[output]
	if !ok {
		return evaluator.Result{}, fmt.Errorf("the decision has no output named %s", output)
	}
	var reason any
	if reasonName != "" {
		if r, ok := row[reasonName]; ok && r.Value != nil {
			reason = r.Value
		}
	}
	return structured(out.Value, reason, nil)
}
