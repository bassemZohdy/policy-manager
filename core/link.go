package core

import (
	"fmt"
	"strings"

	"github.com/bassemZohdy/policy-manager/core/engine"
)

// Linker compiles policies that refer to each other (FR-1.10). It looks
// up the document a reference stands for, compiles it once, and refuses a
// reference that leads back to a policy that is being compiled: the
// references of an environment form a graph without cycles.
//
// A Linker is for one set of policies, for example one bundle or the
// active versions of one environment, and is not safe for concurrent use.
type Linker struct {
	Engines engine.Resolver
	// Options for every compilation. Resolve is set by the Linker.
	Options Options
	// Lookup returns the document a reference to id stands for: the
	// version that answers in the set. nil without an error: there is none.
	Lookup func(id string) (map[string]any, error)

	done  map[string]*linked
	stack []string
}

type linked struct {
	policy *Policy
	err    error
}

// Compile compiles a document with its references resolved. The document
// itself does not have to be the one Lookup returns for its id: it may be
// a draft or another version of a policy in the set.
func (l *Linker) Compile(doc map[string]any) (*Policy, Issues) {
	id, _ := doc["id"].(string)
	l.stack = append(l.stack, id)
	defer func() { l.stack = l.stack[:len(l.stack)-1] }()
	opts := l.Options
	opts.Resolve = l.resolve
	return Compile(doc, l.Engines, opts)
}

// Policy returns the compiled policy a reference to id stands for.
func (l *Linker) Policy(id string) (*Policy, error) {
	l.stack = l.stack[:0]
	return l.resolve(id)
}

func (l *Linker) resolve(id string) (*Policy, error) {
	for i, on := range l.stack {
		if on == id {
			cycle := append(append([]string{}, l.stack[i:]...), id)
			return nil, &ReferenceError{Code: "REFERENCE_CYCLE", Message: "the references form a cycle: " + strings.Join(cycle, " refers to ")}
		}
	}
	if d, ok := l.done[id]; ok {
		return d.policy, d.err
	}
	if l.done == nil {
		l.done = map[string]*linked{}
	}
	d := &linked{}
	remember := true
	defer func() {
		if remember {
			l.done[id] = d
		}
	}()
	if l.Lookup == nil {
		d.err = &ReferenceError{Code: "REFERENCE_NOT_FOUND", Message: fmt.Sprintf("there is no policy %s here", id)}
		return nil, d.err
	}
	doc, err := l.Lookup(id)
	if err != nil {
		d.err = err
		return nil, err
	}
	if doc == nil {
		d.err = &ReferenceError{Code: "REFERENCE_NOT_FOUND", Message: fmt.Sprintf("policy %s is not active here: a reference needs the other policy published to the same environment first", id)}
		return nil, d.err
	}
	if mode, _ := doc["mode"].(string); mode == ModeShadow {
		d.err = &ReferenceError{Code: "REFERENCE_NOT_FOUND", Message: fmt.Sprintf("policy %s is in shadow mode here and gives no verdict to refer to", id)}
		return nil, d.err
	}
	p, issues := l.Compile(doc)
	if issues.HasErrors() {
		code := "REFERENCE_INVALID"
		for _, i := range issues {
			// A cycle found further down is reported as a cycle here too:
			// which policy closes it is a matter of where one starts.
			if i.Severity == "error" && i.Code == "REFERENCE_CYCLE" {
				code = i.Code
			}
		}
		// Not remembered when a cycle was the reason: seen from another
		// starting point the same policy may be fine.
		err := &ReferenceError{Code: code, Message: fmt.Sprintf("policy %s is not valid: %s", id, issues.Error())}
		remember = code != "REFERENCE_CYCLE"
		d.err = err
		return nil, err
	}
	d.policy = p
	return p, nil
}
