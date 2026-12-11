package studio

import (
	"context"
	"slices"
	"strings"
)

// Review and approval (FR-2.15, ADR-025). Where review is required, a
// publish or a promotion does not happen when it is asked for: the request
// is stored, and a second person with the review permission approves or
// rejects it. Approval performs the change, with every check made again.
const (
	ReviewPublish = "publish"
	ReviewPromote = "promote"

	ReviewPending   = "pending"
	ReviewApproved  = "approved"
	ReviewRejected  = "rejected"
	ReviewWithdrawn = "withdrawn"
	// ReviewOutdated: the draft changed or went away after the request.
	ReviewOutdated = "outdated"

	ActionReviewRequest  = "review.request"
	ActionReviewApprove  = "review.approve"
	ActionReviewReject   = "review.reject"
	ActionReviewWithdraw = "review.withdraw"
	ActionReviewOutdated = "review.outdated"

	PermReview = "review"

	maxReviewText = 2000
)

// ReviewOutcome is the answer to a publish or a promotion: the change, or
// the review that now waits for a decision.
type ReviewOutcome struct {
	Review    *Review         `json:"review,omitempty"`
	Version   *VersionSummary `json:"version,omitempty"`
	Promotion *PromotionView  `json:"promotion,omitempty"`
}

// reviewRequired says whether changes to the policies of a namespace wait
// for a review.
func (s *Service) reviewRequired(namespace string) bool {
	if s.ReviewRequired {
		return true
	}
	if ns := s.namespace(namespace); ns != nil {
		return ns.Review == "required"
	}
	return false
}

// ReviewRequiredAnywhere reports whether any policy can need a review, for
// the check at startup that people can be told apart.
func (s *Service) ReviewRequiredAnywhere() bool {
	return s.ReviewRequired || slices.ContainsFunc(s.Namespaces, func(n Namespace) bool { return n.Review == "required" })
}

// authorsSince lists who wrote the draft: everyone who created, saved or
// restored it since the last publish.
func authorsSince(tx Tx, id string) ([]string, error) {
	entries, err := tx.Audit(id, 0, 500)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries { // newest first
		if e.Action == ActionPublish {
			break
		}
		if (e.Action == ActionCreate || e.Action == ActionSave || e.Action == ActionRollback) && !slices.Contains(out, e.Actor) {
			out = append(out, e.Actor)
		}
	}
	slices.Sort(out)
	return out, nil
}

func pendingReview(tx Tx, id, kind, environment string) (*Review, error) {
	list, err := tx.Reviews(id, ReviewPending, 100)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Kind == kind && list[i].Environment == environment {
			return &list[i], nil
		}
	}
	return nil, nil
}

func checkReviewText(name, text string) *Error {
	if len(text) > maxReviewText {
		return errf(CodeMalformed, "'%s' is at most %d characters", name, maxReviewText)
	}
	return nil
}

// RequestPublish publishes the draft, or, where review is required, stores
// the request to publish it. A request is accepted only for a draft that
// could be published now: valid, and passing its saved test cases.
func (s *Service) RequestPublish(ctx context.Context, id string, revision *int, comment string) (*ReviewOutcome, *Error) {
	if e := checkReviewText("comment", comment); e != nil {
		return nil, e
	}
	out := &ReviewOutcome{}
	err := s.Store.Update(ctx, func(tx Tx) error {
		ns, _, err := policyNamespace(tx, id)
		if err != nil {
			return err
		}
		if !s.reviewRequired(ns) {
			// What the publisher wrote goes to the audit log also when
			// nobody has to review it (a GitOps sync writes its commit).
			var extra map[string]any
			if comment != "" {
				extra = map[string]any{"comment": comment}
			}
			out.Version, err = s.publishTx(ctx, tx, id, revision, false, extra)
			if err != errAgentReview {
				return err
			}
			// An agent that would enforce is reviewed also where review
			// is not required otherwise (FR-6.4).
			out.Version = nil
			if !s.PeopleKnown {
				return errf(CodeConflict, "this draft has an agent leaf and mode enforce, which needs the approval of a second person; with a shared token or without authentication Studio cannot tell people apart (studio.auth.mode oidc)")
			}
		}
		dry, err := s.publishTx(ctx, tx, id, revision, true, nil)
		if err != nil {
			return err
		}
		if waiting, err := pendingReview(tx, id, ReviewPublish, ""); err != nil {
			return err
		} else if waiting != nil {
			return errf(CodeConflict, "review %d already asks to publish this draft; it is waiting for a decision", waiting.ID)
		}
		draft, err := tx.Draft(id)
		if err != nil {
			return err
		}
		authors, err := authorsSince(tx, id)
		if err != nil {
			return err
		}
		r := Review{Kind: ReviewPublish, PolicyID: id, Namespace: ns, Revision: draft.Revision, Status: ReviewPending,
			RequestedBy: actorOf(ctx), RequestedAt: s.now(), Comment: comment, Authors: authors, AgentEnforcement: dry.agentReview}
		if r.ID, err = tx.AddReview(r); err != nil {
			return err
		}
		out.Review = &r
		details := map[string]any{"review": r.ID, "kind": r.Kind, "revision": r.Revision}
		if r.AgentEnforcement {
			details["agentEnforcement"] = true
		}
		return s.audit(ctx, tx, ActionReviewRequest, id, details)
	})
	if err != nil {
		return nil, internal(err)
	}
	if out.Version != nil {
		s.announce(s.firstEnvironment(), out.Version.Bundle)
	}
	return out, nil
}

// RequestPromote promotes a version, or, where review is required, stores
// the request to promote it.
func (s *Service) RequestPromote(ctx context.Context, id string, version int, environment, comment string) (*ReviewOutcome, *Error) {
	if e := checkReviewText("comment", comment); e != nil {
		return nil, e
	}
	out := &ReviewOutcome{}
	err := s.Store.Update(ctx, func(tx Tx) error {
		ns, _, err := policyNamespace(tx, id)
		if err != nil {
			return err
		}
		if !s.reviewRequired(ns) {
			out.Promotion, err = s.promoteTx(ctx, tx, id, version, environment, false, nil)
			return err
		}
		dry, err := s.promoteTx(ctx, tx, id, version, environment, true, nil)
		if err != nil {
			return err
		}
		if dry.Bundle != "" {
			out.Promotion = dry // already active there: nothing to review
			return nil
		}
		if waiting, err := pendingReview(tx, id, ReviewPromote, environment); err != nil {
			return err
		} else if waiting != nil {
			return errf(CodeConflict, "review %d already asks to promote version %d of this policy to %s; it is waiting for a decision", waiting.ID, waiting.Version, environment)
		}
		r := Review{Kind: ReviewPromote, PolicyID: id, Namespace: ns, Version: version, Environment: environment, Status: ReviewPending,
			RequestedBy: actorOf(ctx), RequestedAt: s.now(), Comment: comment}
		if r.ID, err = tx.AddReview(r); err != nil {
			return err
		}
		out.Review = &r
		return s.audit(ctx, tx, ActionReviewRequest, id, map[string]any{"review": r.ID, "kind": r.Kind, "version": version, "environment": environment})
	})
	if err != nil {
		return nil, internal(err)
	}
	if out.Promotion != nil && out.Review == nil {
		s.announce(out.Promotion.Environment, out.Promotion.Bundle)
	}
	return out, nil
}

// GetReview returns one review.
func (s *Service) GetReview(ctx context.Context, id int64) (*Review, *Error) {
	var r *Review
	err := s.Store.View(ctx, func(tx Tx) (err error) {
		if r, err = tx.Review(id); err == nil && r == nil {
			return errf(CodeNotFound, "review %d does not exist", id)
		}
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return r, nil
}

// ListReviews returns reviews newest first, of one policy or of all, with
// one status or any.
func (s *Service) ListReviews(ctx context.Context, policyID, status string, limit int) ([]Review, *Error) {
	if limit <= 0 {
		limit = 100
	}
	var out []Review
	err := s.Store.View(ctx, func(tx Tx) (err error) {
		out, err = tx.Reviews(policyID, status, limit)
		return err
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

// ApproveReview performs the change a review asks for. The approver is a
// second person: not the one who asked, and for a publish not one of the
// people who wrote the draft. Every check of the change is made again; if
// one fails, the error is returned and the review keeps waiting.
func (s *Service) ApproveReview(ctx context.Context, id int64, reason string) (*ReviewOutcome, *Error) {
	if e := checkReviewText("reason", reason); e != nil {
		return nil, e
	}
	out := &ReviewOutcome{}
	err := s.Store.Update(ctx, func(tx Tx) error {
		r, err := pending(tx, id)
		if err != nil {
			return err
		}
		actor := actorOf(ctx)
		if actor == r.RequestedBy {
			return errf(CodeForbidden, "you asked for this change; it needs the approval of a second person")
		}
		if slices.Contains(r.Authors, actor) {
			return errf(CodeForbidden, "you wrote part of this draft; it needs the approval of someone who did not")
		}
		extra := map[string]any{"review": r.ID, "requestedBy": r.RequestedBy, "approvedBy": actor}
		switch r.Kind {
		case ReviewPublish:
			rev := r.Revision
			if out.Version, err = s.publishTx(ctx, tx, r.PolicyID, &rev, false, extra); err != nil {
				return err
			}
			r.Version = out.Version.Version
		default:
			if out.Promotion, err = s.promoteTx(ctx, tx, r.PolicyID, r.Version, r.Environment, false, extra); err != nil {
				return err
			}
		}
		now := s.now()
		r.Status, r.DecidedBy, r.DecidedAt, r.Reason = ReviewApproved, actor, &now, reason
		if err := tx.UpdateReview(*r); err != nil {
			return err
		}
		out.Review = r
		return s.audit(ctx, tx, ActionReviewApprove, r.PolicyID, reviewDetails(r))
	})
	if err != nil {
		return nil, internal(err)
	}
	if out.Version != nil {
		s.announce(s.firstEnvironment(), out.Version.Bundle)
	}
	if out.Promotion != nil {
		s.announce(out.Promotion.Environment, out.Promotion.Bundle)
	}
	return out, nil
}

// RejectReview refuses the change, with the reason.
func (s *Service) RejectReview(ctx context.Context, id int64, reason string) (*Review, *Error) {
	if strings.TrimSpace(reason) == "" {
		return nil, errf(CodeMalformed, "'reason' is required: say why the change is refused")
	}
	return s.closeReview(ctx, id, ReviewRejected, ActionReviewReject, reason, false)
}

// WithdrawReview takes a request back. Only the one who asked may.
func (s *Service) WithdrawReview(ctx context.Context, id int64) (*Review, *Error) {
	return s.closeReview(ctx, id, ReviewWithdrawn, ActionReviewWithdraw, "", true)
}

func (s *Service) closeReview(ctx context.Context, id int64, status, action, reason string, requesterOnly bool) (*Review, *Error) {
	if e := checkReviewText("reason", reason); e != nil {
		return nil, e
	}
	var out *Review
	err := s.Store.Update(ctx, func(tx Tx) error {
		r, err := pending(tx, id)
		if err != nil {
			return err
		}
		actor := actorOf(ctx)
		if requesterOnly && actor != r.RequestedBy {
			return errf(CodeForbidden, "only %s, who asked for this change, can withdraw it; a reviewer can reject it", r.RequestedBy)
		}
		now := s.now()
		r.Status, r.DecidedBy, r.DecidedAt, r.Reason = status, actor, &now, reason
		if err := tx.UpdateReview(*r); err != nil {
			return err
		}
		out = r
		return s.audit(ctx, tx, action, r.PolicyID, reviewDetails(r))
	})
	if err != nil {
		return nil, internal(err)
	}
	return out, nil
}

func pending(tx Tx, id int64) (*Review, error) {
	r, err := tx.Review(id)
	if err != nil {
		return nil, err
	}
	if r == nil {
		return nil, errf(CodeNotFound, "review %d does not exist", id)
	}
	if r.Status != ReviewPending {
		return nil, errf(CodeConflict, "review %d is %s; only a pending review can be decided", id, r.Status)
	}
	return r, nil
}

func reviewDetails(r *Review) map[string]any {
	d := map[string]any{"review": r.ID, "kind": r.Kind, "requestedBy": r.RequestedBy}
	if r.AgentEnforcement {
		d["agentEnforcement"] = true
	}
	if r.Version != 0 {
		d["version"] = r.Version
	}
	if r.Kind == ReviewPublish {
		d["revision"] = r.Revision
	} else {
		d["environment"] = r.Environment
	}
	if r.Reason != "" {
		d["reason"] = r.Reason
	}
	return d
}

// outdateReviews closes the pending request to publish a draft that
// changed or went away: what was asked for is no longer there to approve.
// except is the review being approved, if any.
func (s *Service) outdateReviews(ctx context.Context, tx Tx, id string, except int64, why string) error {
	r, err := pendingReview(tx, id, ReviewPublish, "")
	if err != nil || r == nil || r.ID == except {
		return err
	}
	now := s.now()
	r.Status, r.DecidedAt, r.Reason = ReviewOutdated, &now, why
	if err := tx.UpdateReview(*r); err != nil {
		return err
	}
	return s.audit(ctx, tx, ActionReviewOutdated, id, reviewDetails(r))
}
