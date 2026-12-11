package core

import (
	"fmt"
	"sort"
	"strings"
)

// Change is one difference between two policy documents (FR-2.8).
type Change struct {
	// Path points at the value, as a JSON pointer. An element of a list of
	// rules, rows or columns is named by its id, not its position, so a
	// rule keeps its path when another rule is inserted before it.
	Path string `json:"path"`
	Op   string `json:"op"` // added, removed, changed or moved
	From any    `json:"from,omitempty"`
	To   any    `json:"to,omitempty"`
}

// Diff lists the differences from document a to document b, in the order of
// the paths. Two documents that mean the same policy give no changes: the
// order of the keys of an object does not count, and 1 equals 1.0.
func Diff(a, b map[string]any) []Change {
	var out []Change
	diffValue("", normalize(a), normalize(b), &out)
	if out == nil {
		out = []Change{}
	}
	return out
}

func diffValue(path string, a, b any, out *[]Change) {
	if plainEqual(a, b) {
		return
	}
	switch x := a.(type) {
	case map[string]any:
		if y, ok := b.(map[string]any); ok {
			keys := map[string]bool{}
			for k := range x {
				keys[k] = true
			}
			for k := range y {
				keys[k] = true
			}
			sorted := make([]string, 0, len(keys))
			for k := range keys {
				sorted = append(sorted, k)
			}
			sort.Strings(sorted)
			for _, k := range sorted {
				p := path + "/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(k)
				av, inA := x[k]
				bv, inB := y[k]
				switch {
				case !inA:
					*out = append(*out, Change{Path: p, Op: "added", To: bv})
				case !inB:
					*out = append(*out, Change{Path: p, Op: "removed", From: av})
				default:
					diffValue(p, av, bv, out)
				}
			}
			return
		}
	case []any:
		if y, ok := b.([]any); ok {
			if ax, bx := byID(x), byID(y); ax != nil && bx != nil {
				diffByID(path, x, y, ax, bx, out)
				return
			}
			if len(x) == len(y) {
				for i := range x {
					diffValue(fmt.Sprintf("%s/%d", path, i), x[i], y[i], out)
				}
				return
			}
		}
	}
	*out = append(*out, Change{Path: path, Op: "changed", From: a, To: b})
}

// byID indexes a list whose elements are all objects with distinct string
// ids, and returns nil for any other list.
func byID(list []any) map[string]int {
	if len(list) == 0 {
		return map[string]int{}
	}
	idx := make(map[string]int, len(list))
	for i, e := range list {
		m, ok := e.(map[string]any)
		if !ok {
			return nil
		}
		id, ok := m["id"].(string)
		if !ok {
			return nil
		}
		if _, dup := idx[id]; dup {
			return nil
		}
		idx[id] = i
	}
	return idx
}

func diffByID(path string, a, b []any, ax, bx map[string]int, out *[]Change) {
	// The elements both lists have, in the order of each list: an element
	// whose neighbours changed order has moved.
	var commonA, commonB []string
	for _, e := range a {
		if id := e.(map[string]any)["id"].(string); has(bx, id) {
			commonA = append(commonA, id)
		}
	}
	for _, e := range b {
		if id := e.(map[string]any)["id"].(string); has(ax, id) {
			commonB = append(commonB, id)
		}
	}
	posB := map[string]int{}
	for i, id := range commonB {
		posB[id] = i
	}
	for _, e := range a {
		id := e.(map[string]any)["id"].(string)
		p := path + "/" + id
		if !has(bx, id) {
			*out = append(*out, Change{Path: p, Op: "removed", From: e})
			continue
		}
		diffValue(p, e, b[bx[id]], out)
	}
	for i, id := range commonA {
		if posB[id] != i {
			*out = append(*out, Change{Path: path + "/" + id, Op: "moved", From: i, To: posB[id]})
		}
	}
	for _, e := range b {
		if id := e.(map[string]any)["id"].(string); !has(ax, id) {
			*out = append(*out, Change{Path: path + "/" + id, Op: "added", To: e})
		}
	}
}

func has(m map[string]int, k string) bool { _, ok := m[k]; return ok }

// FormatDiff renders changes as text, one line per change.
func FormatDiff(changes []Change) string {
	var b strings.Builder
	for _, c := range changes {
		switch c.Op {
		case "added":
			fmt.Fprintf(&b, "+ %s: %s\n", c.Path, compact(c.To))
		case "removed":
			fmt.Fprintf(&b, "- %s: %s\n", c.Path, compact(c.From))
		case "moved":
			fmt.Fprintf(&b, "~ %s: moved from position %s to %s\n", c.Path, compact(c.From), compact(c.To))
		default:
			fmt.Fprintf(&b, "~ %s: %s -> %s\n", c.Path, compact(c.From), compact(c.To))
		}
	}
	return b.String()
}
