// Package registry holds the condition engines a process can use (ADR-015
// decisions 1 and 2, spec/engine-interface.md). An engine gets in only
// through the conformance gate, so every implementation of a language that
// is registered decides identically, and choosing between them is
// operational configuration that cannot change a decision (FR-6.10,
// FR-6.12). Engines are linked at compile time; nothing is loaded at
// runtime.
package registry

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/bassemZohdy/policy-manager/core/conformance"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/engine/celgo"
	"github.com/bassemZohdy/policy-manager/core/engine/scripted"
)

// Registry maps languages to their registered implementations and to the
// one selected to run. It is safe for concurrent use.
type Registry struct {
	mu       sync.RWMutex
	engines  map[string]map[string]engine.Engine // language -> implementation -> engine
	selected map[string]string                   // language -> implementation
}

// New returns an empty registry.
func New() *Registry {
	return &Registry{engines: map[string]map[string]engine.Engine{}, selected: map[string]string{}}
}

// Register runs the conformance gate on e and adds it when it passes. An
// engine that fails is refused, and the error names the failing vectors.
// The first implementation registered for a language becomes the selected
// one.
func (r *Registry) Register(e engine.Engine) error {
	if err := conformance.Gate(e); err != nil {
		return fmt.Errorf("registry: %w", err)
	}
	caps := e.Capabilities()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.engines[caps.Language] == nil {
		r.engines[caps.Language] = map[string]engine.Engine{}
	}
	if _, dup := r.engines[caps.Language][caps.Implementation]; dup {
		return fmt.Errorf("registry: %s is already registered for %s", caps.Implementation, caps.Language)
	}
	r.engines[caps.Language][caps.Implementation] = e
	if r.selected[caps.Language] == "" {
		r.selected[caps.Language] = caps.Implementation
	}
	return nil
}

// Select chooses which registered implementation runs a language. Only
// implementations that passed the gate can be named.
func (r *Registry) Select(language, implementation string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.engines[language][implementation]; !ok {
		return fmt.Errorf("registry: no implementation %q is registered for %s (registered: %s)", implementation, language, strings.Join(r.implementations(language), ", "))
	}
	r.selected[language] = implementation
	return nil
}

// EngineFor implements engine.Resolver.
func (r *Registry) EngineFor(language string) (engine.Engine, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.engines[language][r.selected[language]]
	return e, ok
}

// Languages implements engine.Resolver.
func (r *Registry) Languages() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.engines))
	for l := range r.engines {
		out = append(out, l)
	}
	sort.Strings(out)
	return out
}

// Implementations lists the registered implementations of a language.
func (r *Registry) Implementations(language string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.implementations(language)
}

func (r *Registry) implementations(language string) []string {
	out := make([]string, 0, len(r.engines[language]))
	for i := range r.engines[language] {
		out = append(out, i)
	}
	sort.Strings(out)
	return out
}

// Selected returns the implementation that runs a language.
func (r *Registry) Selected(language string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.selected[language]
}

var (
	defaultOnce sync.Once
	defaultReg  *Registry
	defaultErr  error
)

// Default returns the registry of the engines built into this binary: the
// reference engine cel-go for cel@1 and the scripted test engine for
// scripted@1. The gate runs once per process, on first use.
func Default() (*Registry, error) {
	defaultOnce.Do(func() {
		r := New()
		cel, err := celgo.New()
		if err != nil {
			defaultErr = err
			return
		}
		for _, e := range []engine.Engine{cel, scripted.New()} {
			if err := r.Register(e); err != nil {
				defaultErr = err
				return
			}
		}
		defaultReg = r
	})
	return defaultReg, defaultErr
}
