package studio

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/bundle"
)

// Environments and promotion (FR-2.11, ADR-020). Studio has an ordered
// list of environments. A publish makes the new version active in the
// first one. A promotion makes a version active in a later one, and only
// a version that was active in the environment before it. Each
// environment has its own bundle, built from the versions active there.

// More actions of the audit log.
const (
	ActionPromote       = "policy.promote"
	ActionInitialize    = "environment.initialize"
	ActionProfileSave   = "profile.save"
	ActionProfileDelete = "profile.delete"
)

type (
	// DeployedIn says which version of a policy is active in an environment.
	DeployedIn struct {
		Environment string `json:"environment"`
		Version     int    `json:"version"`
		Mode        string `json:"mode"`
		// Answering is set when Version is in shadow mode and an earlier
		// version keeps answering callers there (ADR-023).
		Answering int `json:"answering,omitempty"`
	}
	// EnvironmentView is one environment and its current bundle.
	EnvironmentView struct {
		Name      string     `json:"name"`
		Policies  int        `json:"policies"`
		Bundle    string     `json:"bundle,omitempty"`
		UpdatedAt *time.Time `json:"updatedAt,omitempty"`
		// InitialShare: a change to this environment first goes to this
		// percent of its runtimes (ADR-027). Absent when it goes to all.
		InitialShare int `json:"initialShare,omitempty"`
		// Rollout is the rollout in progress, if any.
		Rollout *RolloutView `json:"rollout,omitempty"`
	}
	// PromotionView is the result of a promotion.
	PromotionView struct {
		ID          string `json:"id"`
		Version     int    `json:"version"`
		Environment string `json:"environment"`
		Bundle      string `json:"bundle"`
	}
)

// ParseEnvironments reads the studio.environments setting: names
// separated by commas, in promotion order.
func ParseEnvironments(setting string) ([]string, error) {
	var out []string
	for _, name := range strings.Split(setting, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, fmt.Errorf("an environment name is empty in %q", setting)
		}
		if slices.Contains(out, name) {
			return nil, fmt.Errorf("the environment %q is listed twice", name)
		}
		out = append(out, name)
	}
	return out, nil
}

// ParseEnvironmentKeys reads studio.interfaces.bundles.environmentKeys:
// environment=key entries separated by commas or white space. An
// environment may be listed more than once, to rotate its key. When there
// is no general key, every environment needs one of its own: otherwise the
// environments left out would be open without anyone having said so.
func ParseEnvironmentKeys(setting string, environments []string, generalKey bool) (map[string][]string, error) {
	out := map[string][]string{}
	for _, entry := range strings.FieldsFunc(setting, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		name, key, ok := strings.Cut(entry, "=")
		switch {
		case !ok || name == "":
			return nil, errors.New("every entry has the form environment=key")
		case !slices.Contains(environments, name):
			return nil, fmt.Errorf("'%s' is not an environment of this Studio; the environments are: %s", name, strings.Join(environments, ", "))
		case len(key) < 16:
			return nil, fmt.Errorf("the key of '%s' needs at least 16 characters", name)
		}
		out[name] = append(out[name], key)
	}
	if len(out) > 0 && !generalKey {
		for _, name := range environments {
			if len(out[name]) == 0 {
				return nil, fmt.Errorf("'%s' has no key, and there is no interfaces.bundles.apiKey for it to fall back on", name)
			}
		}
	}
	return out, nil
}

func (s *Service) environments() []string {
	if len(s.Environments) == 0 {
		return []string{"default"}
	}
	return s.Environments
}

func (s *Service) firstEnvironment() string { return s.environments()[0] }

// answeringBehind returns the version that keeps answering in an
// environment while shadow is its active version of the policy: the last
// version made active there that is not in shadow mode. 0 when there is
// none.
func (s *Service) answeringBehind(tx Tx, environment, id string, shadow int) (int, error) {
	history, err := tx.History(environment, id)
	if err != nil {
		return 0, err
	}
	for _, version := range history {
		if version == shadow {
			continue
		}
		v, err := tx.Version(id, version)
		if err != nil {
			return 0, err
		}
		if v != nil && modeOf(v.Document) != core.ModeShadow {
			return version, nil
		}
	}
	return 0, nil
}

// buildBundle builds the bundle of an environment from the versions in
// active, and checks that Verdict will accept it. replace supplies a
// document that is not stored yet (the version being published).
func (s *Service) buildBundle(tx Tx, environment string, active map[string]int, replace map[string]map[string]any) ([]byte, string, error) {
	ids := make([]string, 0, len(active))
	for id := range active {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	policies := make([]map[string]any, 0, len(ids))
	stored := func(id string, version int) (map[string]any, error) {
		v, err := tx.Version(id, version)
		if err != nil {
			return nil, err
		}
		if v == nil {
			return nil, fmt.Errorf("environment %s names %s@%d, which is not in the Registry", environment, id, version)
		}
		doc, err := core.ParseDocument(id+".json", v.Document)
		if err != nil {
			return nil, fmt.Errorf("stored version %s@%d: %w", id, v.Version, err)
		}
		return doc, nil
	}
	for _, id := range ids {
		doc, ok := replace[id]
		if !ok {
			var err error
			if doc, err = stored(id, active[id]); err != nil {
				return nil, "", err
			}
		}
		// A version in shadow mode gives no verdict, so the version it
		// is being tried against stays in the bundle and keeps answering:
		// the last version active here that was not in shadow mode
		// (ADR-023).
		if doc["mode"] == core.ModeShadow {
			version, err := s.answeringBehind(tx, environment, id, active[id])
			if err != nil {
				return nil, "", err
			}
			if version != 0 {
				earlier, err := stored(id, version)
				if err != nil {
					return nil, "", err
				}
				policies = append(policies, earlier)
			}
		}
		policies = append(policies, doc)
	}
	// Every bundle of an environment gets the next sequence, so that a
	// runtime can tell an older bundle from a newer one (ADR-022).
	sequence := int64(1)
	prev, err := tx.CurrentBundle(environment)
	if err != nil {
		return nil, "", err
	}
	if prev != nil {
		last, err := bundle.Sequence(prev.Raw)
		if err != nil {
			return nil, "", fmt.Errorf("the current bundle of %s: %w", environment, err)
		}
		sequence = last + 1
	}
	raw, hash, err := bundle.BuildSequenced(environment, sequence, policies)
	if err != nil {
		return nil, "", err
	}
	// What is published must be what Verdict will accept.
	if _, err := bundle.Load(raw, s.Engines, bundle.LoadOptions{Compile: core.Options{MaxRules: s.MaxRules, Evaluators: s.Evaluators}}); err != nil {
		// Each version was valid when it was published, so what is wrong
		// is between policies: a reference to a policy that is not active
		// here, a cycle, or outcome types that no longer match. That is a
		// reason to refuse the change, and the caller needs to read it.
		return nil, "", errf(CodeConflict, "this would leave %s with policies that cannot run together: %s", environment, strings.TrimPrefix(err.Error(), "bundle: "))
	}
	return raw, hash, nil
}

// Promote makes a published version the active one in an environment and
// rebuilds that environment's bundle. The version is the stored one,
// unchanged: what reaches the environment is what was published and
// tried in the environment before it.
func (s *Service) Promote(ctx context.Context, id string, version int, environment string) (*PromotionView, *Error) {
	var out *PromotionView
	err := s.Store.Update(ctx, func(tx Tx) (err error) {
		out, err = s.promoteTx(ctx, tx, id, version, environment, false, nil)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	s.announce(out.Environment, out.Bundle)
	return out, nil
}

// promoteTx is Promote inside a transaction. With dryRun it makes every
// check and writes nothing. extra is added to the audit entry.
func (s *Service) promoteTx(ctx context.Context, tx Tx, id string, version int, environment string, dryRun bool, extra map[string]any) (*PromotionView, error) {
	envs := s.environments()
	at := slices.Index(envs, environment)
	if at < 0 {
		return nil, errf(CodeMalformed, "'%s' is not an environment of this Studio; the environments are: %s", environment, strings.Join(envs, ", "))
	}
	v, err := tx.Version(id, version)
	if err != nil {
		return nil, err
	}
	if v == nil {
		if latest, err := latestOf(tx, id); err != nil {
			return nil, err
		} else if latest == nil {
			return nil, errf(CodeNotFound, "policy '%s' has no published version", id)
		}
		return nil, errf(CodeNotFound, "policy '%s' has no version %d", id, version)
	}
	if at > 0 {
		before, err := tx.Deployed(envs[at-1], id, version)
		if err != nil {
			return nil, err
		}
		if !before {
			return nil, errf(CodeConflict, "version %d of '%s' was never active in %s; promote it there first", version, id, envs[at-1])
		}
	}
	active, err := tx.Active(environment)
	if err != nil {
		return nil, err
	}
	previous := active[id]
	if previous == version {
		// Already there: nothing changes and nothing is recorded.
		b, err := tx.CurrentBundle(environment)
		if err != nil {
			return nil, err
		}
		if b != nil {
			return &PromotionView{ID: id, Version: version, Environment: environment, Bundle: b.Hash}, nil
		}
	}
	before := maps.Clone(active)
	active[id] = version
	raw, hash, err := s.buildBundle(tx, environment, active, nil)
	if err != nil {
		return nil, err
	}
	if dryRun {
		return &PromotionView{ID: id, Version: version, Environment: environment}, nil
	}
	stable, err := tx.CurrentBundle(environment)
	if err != nil {
		return nil, err
	}
	now := s.now()
	if err := tx.AddDeployment(Deployment{Environment: environment, PolicyID: id, Version: version, At: now}); err != nil {
		return nil, err
	}
	if err := tx.PutBundle(Bundle{Environment: environment, Hash: hash, Raw: raw, CreatedAt: now}); err != nil {
		return nil, err
	}
	share, err := s.stage(ctx, tx, environment, stable, before, hash)
	if err != nil {
		return nil, err
	}
	details := map[string]any{"version": version, "environment": environment, "bundle": hash, "mode": modeOf(v.Document)}
	if share < 100 {
		details["rolloutShare"] = share
	}
	if previous != 0 {
		details["previousVersion"] = previous
	}
	for k, v := range extra {
		details[k] = v
	}
	if err := s.audit(ctx, tx, ActionPromote, id, details); err != nil {
		return nil, err
	}
	return &PromotionView{ID: id, Version: version, Environment: environment, Bundle: hash}, nil
}

// Initialize prepares a Registry that was filled before environments
// existed: the latest version of every policy becomes active in the first
// environment and that environment's bundle is built. It does nothing
// once any deployment is recorded.
func (s *Service) Initialize(ctx context.Context) error {
	return s.Store.Update(WithActor(ctx, "studio"), func(tx Tx) error {
		if any, err := tx.AnyDeployment(); err != nil || any {
			return err
		}
		latest, err := tx.LatestVersions()
		if err != nil || len(latest) == 0 {
			return err
		}
		env, now, active := s.firstEnvironment(), s.now(), map[string]int{}
		for _, v := range latest {
			active[v.PolicyID] = v.Version
			if err := tx.AddDeployment(Deployment{Environment: env, PolicyID: v.PolicyID, Version: v.Version, At: now}); err != nil {
				return err
			}
		}
		raw, hash, err := s.buildBundle(tx, env, active, nil)
		if err != nil {
			return err
		}
		if err := tx.PutBundle(Bundle{Environment: env, Hash: hash, Raw: raw, CreatedAt: now}); err != nil {
			return err
		}
		return s.audit(WithActor(ctx, "studio"), tx, ActionInitialize, "", map[string]any{"environment": env, "policies": len(latest), "bundle": hash})
	})
}

// ListEnvironments returns the environments in promotion order.
func (s *Service) ListEnvironments(ctx context.Context) ([]EnvironmentView, *Error) {
	out := []EnvironmentView{}
	rolling := false
	err := s.Store.View(ctx, func(tx Tx) error {
		for _, name := range s.environments() {
			active, err := tx.Active(name)
			if err != nil {
				return err
			}
			e := EnvironmentView{Name: name, Policies: len(active)}
			b, err := tx.CurrentBundle(name)
			if err != nil {
				return err
			}
			if b != nil {
				at := b.CreatedAt
				e.Bundle, e.UpdatedAt = b.Hash, &at
			}
			if share := s.RolloutShares[name]; share >= 1 && share <= 99 {
				e.InitialShare = share
			}
			r, err := tx.Rollout(name)
			if err != nil {
				return err
			}
			if r != nil {
				e.Rollout = &RolloutView{Share: r.Share, Bundle: e.Bundle, StableBundle: r.StableBundle, StartedAt: r.StartedAt, StartedBy: r.StartedBy}
				rolling = true
			}
			out = append(out, e)
		}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	if rolling {
		// How the runtimes seen lately divide between the two bundles.
		runtimes, err := s.Store.Runtimes(ctx)
		if err != nil {
			return nil, internal(err)
		}
		for i := range out {
			if r := out[i].Rollout; r != nil {
				for _, rt := range runtimes {
					switch {
					case rt.Environment != out[i].Name:
					case inShare(rt.ID, r.Share):
						r.RuntimesInShare++
					default:
						r.RuntimesOutside++
					}
				}
			}
		}
	}
	return out, nil
}

// deployedIn lists where a policy is active, in promotion order.
func (s *Service) deployedIn(tx Tx, id string) ([]DeployedIn, error) {
	var out []DeployedIn
	for _, name := range s.environments() {
		active, err := tx.Active(name)
		if err != nil {
			return nil, err
		}
		version, ok := active[id]
		if !ok {
			continue
		}
		d := DeployedIn{Environment: name, Version: version}
		v, err := tx.Version(id, version)
		if err != nil {
			return nil, err
		}
		if v != nil {
			d.Mode = modeOf(v.Document)
		}
		if d.Mode == core.ModeShadow {
			if d.Answering, err = s.answeringBehind(tx, name, id, version); err != nil {
				return nil, err
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// EnvironmentBundle returns the current bundle of an environment. An
// empty name means the only environment, and is refused when there are
// several: a runtime must say which one it belongs to.
func (s *Service) EnvironmentBundle(ctx context.Context, environment string) (*Bundle, *Error) {
	environment, e := s.RuntimeEnvironment(environment)
	if e != nil {
		return nil, e
	}
	var b *Bundle
	err := s.Store.View(ctx, func(tx Tx) (err error) {
		b, err = tx.CurrentBundle(environment)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	if b == nil {
		return nil, errf(CodeNotFound, "nothing has been deployed to %s yet", environment)
	}
	return b, nil
}

// RuntimeEnvironment is the environment a runtime means when it asks with
// this name: the name itself when Studio has it, and the only environment
// when the name is empty.
func (s *Service) RuntimeEnvironment(environment string) (string, *Error) {
	envs := s.environments()
	switch {
	case environment == "" && len(envs) > 1:
		return "", errf(CodeMalformed, "this Studio has several environments (%s); name one with the query parameter 'environment' (verdict.sync.environment)", strings.Join(envs, ", "))
	case environment == "":
		return envs[0], nil
	case !slices.Contains(envs, environment):
		return "", errf(CodeNotFound, "'%s' is not an environment of this Studio", environment)
	}
	return environment, nil
}

// ---- custom profiles (FR-7.7) -------------------------------------------

// ListProfiles returns the built-in profiles, those of the profiles
// directory and those stored in the Registry, sorted by id.
func (s *Service) ListProfiles(ctx context.Context) ([]config.Profile, *Error) {
	out := append([]config.Profile{}, s.Profiles...)
	err := s.Store.View(ctx, func(tx Tx) error {
		stored, err := tx.Profiles()
		if err != nil {
			return err
		}
		for id, raw := range stored {
			p, err := config.ParseProfile(id, raw)
			if err != nil {
				// Stored under an older schema: left out and not fatal,
				// so one bad profile cannot take the list away.
				continue
			}
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		return nil, internal(err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Service) fixedProfile(id string) bool {
	return slices.ContainsFunc(s.Profiles, func(p config.Profile) bool { return p.ID == id })
}

// PutProfile stores a custom profile in the Registry, new or replacing
// the stored one with that id.
func (s *Service) PutProfile(ctx context.Context, id string, raw json.RawMessage) (*config.Profile, *Error) {
	if s.MaxPolicyBytes > 0 && len(raw) > s.MaxPolicyBytes {
		return nil, errf(CodeTooLarge, "the profile is larger than %d bytes", s.MaxPolicyBytes)
	}
	p, perr := config.ParseProfile(id, raw)
	if perr != nil {
		return nil, errf(CodeMalformed, "%s", perr.Error())
	}
	if p.ID != id {
		return nil, errf(CodeMalformed, "the profile's id is '%s', the address says '%s'", p.ID, id)
	}
	if s.fixedProfile(id) {
		return nil, errf(CodeConflict, "'%s' is a built-in profile or comes from the profiles directory, and cannot be replaced through the API", id)
	}
	err := s.Store.Update(ctx, func(tx Tx) error {
		if err := tx.PutProfile(id, raw); err != nil {
			return err
		}
		return s.audit(ctx, tx, ActionProfileSave, "", map[string]any{"profile": id})
	})
	if err != nil {
		return nil, internal(err)
	}
	return &p, nil
}

// DeleteProfile removes a custom profile. Policies made from it are not
// affected: a profile only pre-fills a new policy.
func (s *Service) DeleteProfile(ctx context.Context, id string) *Error {
	if s.fixedProfile(id) {
		return errf(CodeConflict, "'%s' is a built-in profile or comes from the profiles directory, and cannot be removed through the API", id)
	}
	err := s.Store.Update(ctx, func(tx Tx) error {
		stored, err := tx.Profiles()
		if err != nil {
			return err
		}
		if _, ok := stored[id]; !ok {
			return errf(CodeNotFound, "there is no custom profile '%s'", id)
		}
		if err := tx.DeleteProfile(id); err != nil {
			return err
		}
		return s.audit(ctx, tx, ActionProfileDelete, "", map[string]any{"profile": id})
	})
	if err != nil {
		return internal(err)
	}
	return nil
}

// modeOf reads the mode of a stored policy document for the audit log.
func modeOf(document []byte) string {
	var doc struct {
		Mode string `json:"mode"`
	}
	_ = json.Unmarshal(document, &doc)
	return doc.Mode
}
