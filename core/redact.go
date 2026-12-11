package core

import (
	"strconv"
	"strings"
)

// Redacted replaces a value that a policy keeps out of the decision log.
const Redacted = "[REDACTED]"

// Redaction is the log.redact setting of a policy (FR-5.3): the parts of
// the input and the output that must not reach a decision sink. It never
// changes a decision or what the caller receives.
type Redaction struct {
	input  [][]string // paths below the input
	output [][]string // paths below the output: outcome, reason, obligations
}

// newRedaction compiles the JSON pointers of log.redact. The schema has
// already checked their form.
func newRedaction(pointers []any) *Redaction {
	if len(pointers) == 0 {
		return nil
	}
	r := &Redaction{}
	for _, p := range pointers {
		s, _ := p.(string)
		parts := strings.Split(strings.TrimPrefix(s, "/"), "/")
		for i := range parts {
			parts[i] = strings.NewReplacer("~1", "/", "~0", "~").Replace(parts[i])
		}
		switch parts[0] {
		case "input":
			r.input = append(r.input, parts[1:])
		case "output":
			r.output = append(r.output, parts[1:])
		}
	}
	return r
}

// Apply returns the input and the output as they may be logged. The
// arguments are not changed: the caller's copies stay as they are. With any
// redaction set, the free-text detail of the trace is hidden too, since an
// engine may quote input values in an error message.
func (r *Redaction) Apply(input map[string]any, out Output) (map[string]any, Output) {
	if r == nil {
		return input, out
	}
	for _, path := range r.input {
		if v, changed := redactAt(input, path); changed {
			input = v.(map[string]any)
		}
	}
	for _, path := range r.output {
		switch path[0] {
		case "outcome":
			if out.Outcome != nil {
				out.Outcome, _ = redactAt(out.Outcome, path[1:])
			}
		case "reason":
			if out.Reason != "" {
				out.Reason = Redacted
			}
		case "obligations":
			list := make([]any, len(out.Obligations))
			for i, o := range out.Obligations {
				list[i] = o
			}
			if v, changed := redactAt(list, path[1:]); changed {
				if _, whole := v.(string); whole {
					out.Obligations = []map[string]any{{"redacted": true}}
				} else {
					next := make([]map[string]any, len(list))
					for i, o := range v.([]any) {
						if m, ok := o.(map[string]any); ok {
							next[i] = m
						} else {
							next[i] = map[string]any{"redacted": true}
						}
					}
					out.Obligations = next
				}
			}
		}
	}
	if out.Trace.Indeterminate != nil && out.Trace.Indeterminate.Message != "" {
		ind := *out.Trace.Indeterminate
		ind.Message = Redacted
		out.Trace.Indeterminate = &ind
	}
	for i, n := range out.Trace.Evaluated {
		if n.Error != "" {
			evaluated := append([]TraceNode(nil), out.Trace.Evaluated...)
			for j := i; j < len(evaluated); j++ {
				if evaluated[j].Error != "" {
					evaluated[j].Error = Redacted
				}
			}
			out.Trace.Evaluated = evaluated
			break
		}
	}
	return input, out
}

// redactAt returns v with the value at path replaced, copying only the
// containers on the way. A path that is not there changes nothing. The
// segment * stands for every key of an object and every element of a list.
func redactAt(v any, path []string) (any, bool) {
	if len(path) == 0 {
		return Redacted, true
	}
	seg, rest := path[0], path[1:]
	switch x := v.(type) {
	case map[string]any:
		var out map[string]any
		set := func(k string) {
			child, ok := x[k]
			if !ok {
				return
			}
			if nv, changed := redactAt(child, rest); changed {
				if out == nil {
					out = make(map[string]any, len(x))
					for kk, vv := range x {
						out[kk] = vv
					}
				}
				out[k] = nv
			}
		}
		if seg == "*" {
			for k := range x {
				set(k)
			}
		} else {
			set(seg)
		}
		if out != nil {
			return out, true
		}
	case []any:
		var out []any
		set := func(i int) {
			if nv, changed := redactAt(x[i], rest); changed {
				if out == nil {
					out = append([]any(nil), x...)
				}
				out[i] = nv
			}
		}
		if seg == "*" {
			for i := range x {
				set(i)
			}
		} else if i, err := strconv.Atoi(seg); err == nil && i >= 0 && i < len(x) {
			set(i)
		}
		if out != nil {
			return out, true
		}
	}
	return v, false
}
