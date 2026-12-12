// Command conformance-driver is the driver of the Go SDK for the SDK
// conformance harness (sdk/README.md): it reads one request per line,
// sends it with the SDK, and writes what the SDK returned.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"

	policymanager "github.com/bassemZohdy/policy-manager/sdk/go"
)

func main() {
	out := json.NewEncoder(os.Stdout)
	out.Encode(map[string]any{"ready": true, "sdk": "go"})
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64<<10), 8<<20)
	for in.Scan() {
		var msg struct {
			Op      string `json:"op"`
			Request any    `json:"request"`
			APIKey  string `json:"apiKey"`
			BaseURL string `json:"baseUrl"`
		}
		if err := json.Unmarshal(in.Bytes(), &msg); err != nil {
			out.Encode(map[string]any{"error": map[string]any{"code": "DRIVER", "message": err.Error()}})
			continue
		}
		out.Encode(answer(msg.Op, msg.Request, msg.APIKey, msg.BaseURL))
	}
}

// typed turns the request of a vector into the SDK's request. ok is false
// for a request the typed API cannot say: such a request never leaves a
// program that uses the SDK.
func typed(request any) (r policymanager.Request, ok bool) {
	m, isObject := request.(map[string]any)
	if !isObject {
		return r, false
	}
	for key := range m {
		if key != "policy" && key != "version" && key != "input" {
			return r, false
		}
	}
	if r.Policy, ok = m["policy"].(string); !ok {
		return r, false
	}
	if r.Input, ok = m["input"].(map[string]any); !ok {
		return r, false // a missing input is sent as {} by the SDK, so "no input" cannot be said
	}
	if v, has := m["version"]; has {
		f, isNumber := v.(float64)
		if !isNumber || f != math.Trunc(f) || f == 0 { // 0 means "the active version" in the SDK
			return r, false
		}
		r.Version = int(f)
	}
	return r, true
}

func answer(op string, request any, key, base string) map[string]any {
	if key == "" {
		key = os.Getenv("PM_SDK_API_KEY")
	}
	if base == "" {
		base = os.Getenv("PM_SDK_BASE_URL")
	}
	client, err := policymanager.New(base, policymanager.WithAPIKey(key))
	if err != nil {
		return map[string]any{"error": map[string]any{"code": "DRIVER", "message": err.Error()}}
	}
	r, ok := typed(request)
	if !ok {
		return map[string]any{"notExpressible": true}
	}
	failed := func(err error) map[string]any {
		var e *policymanager.Error
		if !errors.As(err, &e) {
			return map[string]any{"error": map[string]any{"code": "DRIVER", "message": "the SDK returned an error that is not *Error: " + err.Error()}}
		}
		return map[string]any{"error": map[string]any{"code": e.Code, "message": e.Message}}
	}
	var d *policymanager.Decision
	switch op {
	case "decide":
		if d, err = client.Decide(context.Background(), r); err != nil {
			return failed(err)
		}
	case "batch":
		results, err := client.DecideBatch(context.Background(), []policymanager.Request{r})
		if err != nil {
			return failed(err)
		}
		if results[0].Err != nil {
			return failed(results[0].Err)
		}
		d = results[0].Decision
	default:
		return map[string]any{"error": map[string]any{"code": "DRIVER", "message": "unknown op " + op}}
	}
	// The output is written from the fields a program reads, so that a
	// field the SDK got wrong fails a vector.
	trace := map[string]any{}
	for k, v := range d.Trace.Raw {
		trace[k] = v
	}
	trace["policy"], trace["version"], trace["mode"], trace["bundle"] = d.Trace.Policy, d.Trace.Version, d.Trace.Mode, d.Trace.Bundle
	output := map[string]any{"status": d.Status, "obligations": d.Obligations, "trace": trace}
	if d.Outcome != nil {
		output["outcome"] = d.Outcome
	}
	if d.Reason != "" {
		output["reason"] = d.Reason
	}
	return map[string]any{"output": output}
}
