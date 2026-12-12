package studio

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---- gradual rollout and rollback (FR-3.6, ADR-027) ------------------------
//
// An environment with an initial share takes every change in steps: the
// new bundle goes to that share of its runtimes, and the others keep the
// bundle from before. Raising the share to 100 ends the rollout. A
// rollback makes the versions from before active again, in a new bundle
// that every runtime takes at once.

// More actions of the audit log. They are about an environment and name
// no policy.
const (
	ActionRolloutStart    = "rollout.start"
	ActionRolloutRaise    = "rollout.raise"
	ActionRolloutComplete = "rollout.complete"
	ActionEnvRollback     = "environment.rollback"
)

// ParseRolloutShares reads studio.distribution.rollout.initialShare:
// environment=percent entries separated by commas.
func ParseRolloutShares(setting string, environments []string) (map[string]int, error) {
	out := map[string]int{}
	for _, entry := range strings.Split(setting, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		env, value, ok := strings.Cut(entry, "=")
		env = strings.TrimSpace(env)
		share, err := strconv.Atoi(strings.TrimSpace(value))
		if !ok || err != nil || share < 1 || share > 100 {
			return nil, fmt.Errorf("'%s' is not environment=percent with a percent from 1 to 100", entry)
		}
		if !slices.Contains(environments, env) {
			return nil, fmt.Errorf("'%s' is not an environment of this Studio; the environments are: %s", env, strings.Join(environments, ", "))
		}
		if _, twice := out[env]; twice {
			return nil, fmt.Errorf("environment '%s' is listed twice", env)
		}
		out[env] = share
	}
	return out, nil
}

// RolloutBucket places a runtime instance in one of a hundred buckets,
// 0 to 99. An instance is in a share of n percent when its bucket is below
// n, so raising the share only ever adds instances, and the same instances
// go first in every rollout.
func RolloutBucket(instance string) int {
	sum := sha256.Sum256([]byte(instance))
	return int(binary.BigEndian.Uint32(sum[:4]) % 100)
}

// inShare says whether an instance gets the bundle being rolled out. One
// that does not say who it is waits for the rollout to end.
func inShare(instance string, share int) bool {
	return instanceID.MatchString(instance) && RolloutBucket(instance) < share
}

// RolloutView is the rollout in progress in an environment.
type RolloutView struct {
	Share        int       `json:"share"`
	Bundle       string    `json:"bundle"`       // what the share gets
	StableBundle string    `json:"stableBundle"` // what the others keep
	StartedAt    time.Time `json:"startedAt"`
	StartedBy    string    `json:"startedBy"`
	// The runtimes seen lately, by which of the two bundles they are
	// meant to have.
	RuntimesInShare int `json:"runtimesInShare"`
	RuntimesOutside int `json:"runtimesOutside"`
}

// stage is called when an environment got a new bundle. Where the
// environment takes changes in steps and no rollout is in progress, it
// starts one: previous, the bundle from before, stays what the runtimes
// outside the share get. It returns the share, or 100 when every runtime
// gets the new bundle.
func (s *Service) stage(ctx context.Context, tx Tx, environment string, previous *Bundle, previousActive map[string]int, hash string) (int, error) {
	if r, err := tx.Rollout(environment); err != nil {
		return 0, err
	} else if r != nil {
		return r.Share, nil // the rollout in progress now carries the newer bundle
	}
	share := s.RolloutShares[environment]
	if share < 1 || share > 99 || previous == nil {
		return 100, nil // no steps here, or nothing to keep the others on
	}
	r := Rollout{Environment: environment, Share: share, StableBundle: previous.Hash, StableActive: previousActive, StartedAt: s.now(), StartedBy: actorOf(ctx)}
	if err := tx.PutRollout(r); err != nil {
		return 0, err
	}
	return share, s.audit(ctx, tx, ActionRolloutStart, "", map[string]any{"environment": environment, "share": share, "bundle": hash, "stableBundle": previous.Hash})
}

// BundleFor returns the bundle a runtime instance of an environment is
// meant to have: the current one, or during a rollout the stable one for
// an instance outside the share.
func (s *Service) BundleFor(ctx context.Context, environment, instance string) (*Bundle, *Error) {
	environment, e := s.RuntimeEnvironment(environment)
	if e != nil {
		return nil, e
	}
	var b *Bundle
	err := s.Store.View(ctx, func(tx Tx) (err error) {
		if r, err := tx.Rollout(environment); err != nil {
			return err
		} else if r != nil && !inShare(instance, r.Share) {
			if b, err = tx.Bundle(environment, r.StableBundle); err != nil || b != nil {
				return err
			}
		}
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

func (s *Service) knownEnvironment(environment string) *Error {
	if envs := s.environments(); !slices.Contains(envs, environment) {
		return errf(CodeNotFound, "'%s' is not an environment of this Studio; the environments are: %s", environment, strings.Join(envs, ", "))
	}
	return nil
}

// RaiseRollout sends the bundle being rolled out to a larger share of the
// environment's runtimes. A share of 100 ends the rollout: every runtime
// gets the bundle. The share cannot be lowered, because a runtime does not
// go back to an older bundle (ADR-022); RollBackEnvironment is the way back.
func (s *Service) RaiseRollout(ctx context.Context, environment string, share int) (*EnvironmentView, *Error) {
	if e := s.knownEnvironment(environment); e != nil {
		return nil, e
	}
	if share < 1 || share > 100 {
		return nil, errf(CodeMalformed, "'share' is a percent from 1 to 100")
	}
	var hash string
	err := s.Store.Update(ctx, func(tx Tx) error {
		r, err := tx.Rollout(environment)
		if err != nil {
			return err
		}
		if r == nil {
			return errf(CodeConflict, "no rollout is in progress in %s: every runtime already gets its current bundle", environment)
		}
		if share <= r.Share {
			return errf(CodeConflict, "the rollout in %s is at %d percent and can only be raised; to take the change back, roll the environment back", environment, r.Share)
		}
		if hash, err = tx.BundleHash(environment); err != nil {
			return err
		}
		details := map[string]any{"environment": environment, "from": r.Share, "share": share, "bundle": hash}
		if share == 100 {
			if err := tx.DeleteRollout(environment); err != nil {
				return err
			}
			return s.audit(ctx, tx, ActionRolloutComplete, "", details)
		}
		r.Share = share
		if err := tx.PutRollout(*r); err != nil {
			return err
		}
		return s.audit(ctx, tx, ActionRolloutRaise, "", details)
	})
	if err != nil {
		return nil, internal(err)
	}
	s.nudge(environment, hash)
	return s.environment(ctx, environment)
}

// RollBackEnvironment makes the versions from before the last change active again
// in an environment, and gives the bundle built from them to every
// runtime at once. During a rollout, "before" is the stable state the
// runtimes outside the share still have, and the rollout ends. Otherwise
// it is the state before the newest deployment. The bundle is a new one
// with the next sequence, so that runtimes accept it (ADR-022).
func (s *Service) RollBackEnvironment(ctx context.Context, environment string) (*EnvironmentView, *Error) {
	if e := s.knownEnvironment(environment); e != nil {
		return nil, e
	}
	var hash string
	err := s.Store.Update(ctx, func(tx Tx) error {
		active, err := tx.Active(environment)
		if err != nil {
			return err
		}
		r, err := tx.Rollout(environment)
		if err != nil {
			return err
		}
		var target map[string]int
		details := map[string]any{"environment": environment}
		if r != nil {
			target = r.StableActive
			details["rollout"], details["share"] = "withdrawn", r.Share
		} else {
			last, err := tx.LastDeployment(environment)
			if err != nil {
				return err
			}
			if last == nil {
				return errf(CodeConflict, "nothing has been deployed to %s yet, so there is nothing to roll back", environment)
			}
			// Undo the newest deployment: the policy goes back to the
			// version it had before, or out of the environment.
			target = maps.Clone(active)
			history, err := tx.History(environment, last.PolicyID)
			if err != nil {
				return err
			}
			switch {
			case last.Removed:
				target[last.PolicyID] = last.Version
			case len(history) > 1:
				target[last.PolicyID] = history[1]
			default:
				delete(target, last.PolicyID)
			}
		}
		if len(target) == 0 {
			return errf(CodeConflict, "rolling %s back would leave it without any policy, and a bundle needs one; promote or publish the version you want instead", environment)
		}
		restored := map[string]any{}
		now := s.now()
		ids := slices.Sorted(maps.Keys(active))
		for id := range target {
			if _, ok := active[id]; !ok {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		for _, id := range ids {
			was, will := active[id], target[id]
			if was == will {
				continue
			}
			d := Deployment{Environment: environment, PolicyID: id, Version: will, At: now}
			if will == 0 {
				d.Version, d.Removed = was, true
				restored[id] = "removed"
			} else {
				restored[id] = will
			}
			if err := tx.AddDeployment(d); err != nil {
				return err
			}
		}
		if len(restored) == 0 {
			return errf(CodeConflict, "%s already has the versions from before; there is nothing to roll back", environment)
		}
		raw, h, err := s.buildBundle(tx, environment, target, nil)
		if err != nil {
			return err
		}
		hash = h
		if err := tx.PutBundle(Bundle{Environment: environment, Hash: hash, Raw: raw, CreatedAt: now}); err != nil {
			return err
		}
		// A rollback is not staged: every runtime gets it.
		if err := tx.DeleteRollout(environment); err != nil {
			return err
		}
		details["bundle"], details["restored"] = hash, restored
		return s.audit(ctx, tx, ActionEnvRollback, "", details)
	})
	if err != nil {
		return nil, internal(err)
	}
	s.announce(environment, hash)
	return s.environment(ctx, environment)
}

// environment returns the view of one environment.
func (s *Service) environment(ctx context.Context, name string) (*EnvironmentView, *Error) {
	all, e := s.ListEnvironments(ctx)
	if e != nil {
		return nil, e
	}
	for i := range all {
		if all[i].Name == name {
			return &all[i], nil
		}
	}
	return nil, errf(CodeNotFound, "'%s' is not an environment of this Studio", name)
}

// nudge tells the notification streams of an environment to look again
// although its bundle did not change: more runtimes are now meant to have
// it.
func (s *Service) nudge(environment, hash string) {
	if s.Nudge != nil && hash != "" {
		s.Nudge(environment, hash)
	}
}
