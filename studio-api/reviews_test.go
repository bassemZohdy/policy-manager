package studio

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/core/authn/authntest"
)

// reviewStudio is a Studio where every publish and promotion needs a
// review, with two environments.
func reviewStudio(t *testing.T, store Store) (*authntest.Issuer, client) {
	t.Helper()
	iss := authntest.New(oidcAudience)
	t.Cleanup(iss.Close)
	_, c := newStudio(t, store, "PM_STUDIO_AUTH_MODE=oidc", "PM_STUDIO_AUTH_OIDC_ISSUER="+iss.URL, "PM_STUDIO_AUTH_OIDC_AUDIENCE="+oidcAudience,
		"PM_STUDIO_REVIEW_REQUIRED=true", "PM_STUDIO_ENVIRONMENTS=dev,prod")
	c.token = ""
	return iss, c
}

func auditActions(t *testing.T, c client, id string) []string {
	t.Helper()
	_, m, _, _ := c.do("GET", "/v1/audit?policy="+id, nil)
	out := []string{}
	for _, e := range m["entries"].([]any) {
		e := e.(map[string]any)
		out = append([]string{fmt.Sprintf("%s by %s", e["action"], e["actor"])}, out...)
	}
	return out
}

// FR-2.15: with review required, a publish and a promotion wait for the
// approval of a second person with the review permission; nobody approves
// what they asked for or wrote; and the audit log has every step.
func TestReviewBeforePublishAndPromotion(t *testing.T) {
	eachStore(t, func(t *testing.T, store Store) {
		iss, c := reviewStudio(t, store)
		author := c.as(iss, "dana", "author", "reviewer")      // writes, and may review others
		publisher := c.as(iss, "sam", "publisher", "reviewer") // asks, and may review others
		reviewer := c.as(iss, "rae", "reviewer")
		viewer := c.as(iss, "vic", "viewer")
		doc := example(t, "guardrail-agent-tool.yaml")
		delete(doc, "version")
		id := doc["id"].(string)
		if s, m, _, _ := author.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
			t.Fatalf("create: %d %v", s, m)
		}

		// Asking to publish stores a review and publishes nothing.
		s, m, _, raw := publisher.do("POST", "/v1/policies/"+id+"/publish", map[string]any{"comment": "first version"})
		if s != 202 || m["status"] != "pending" || m["kind"] != "publish" || m["requestedBy"] != "sam" || fmt.Sprint(m["authors"]) != "[dana]" || m["comment"] != "first version" {
			t.Fatalf("a publish must wait for review: %d %v", s, m)
		}
		conforms(t, "review", api+"Review", raw)
		first := fmt.Sprint(m["id"])
		if b := bundleOf(t, c.as(iss, "x", "viewer"), "dev"); b.status != 404 {
			t.Fatalf("nothing is published before the approval: %d", b.status)
		}
		if s, m, _, _ := publisher.do("POST", "/v1/policies/"+id+"/publish", nil); s != 409 || !strings.Contains(fmt.Sprint(m), "already asks to publish") {
			t.Errorf("a second request for the same draft: %d %v", s, m)
		}

		// Who may not approve: the one who asked, the one who wrote it,
		// and someone without the permission.
		for name, tc := range map[string]struct {
			as   client
			want string
		}{
			"the requester": {publisher, "you asked for this change"},
			"the author":    {author, "you wrote part of this draft"},
			"a viewer":      {viewer, "needs the permission 'review'"},
		} {
			if s, m, _, _ := tc.as.do("POST", "/v1/reviews/"+first+"/approve", nil); s != 403 || !strings.Contains(fmt.Sprint(m), tc.want) {
				t.Errorf("%s must not approve: %d %v", name, s, m)
			}
		}
		// A rejection needs a reason, and leaves the draft as it is.
		if s, m, _, _ := reviewer.do("POST", "/v1/reviews/"+first+"/reject", nil); s != 400 {
			t.Errorf("a rejection without a reason: %d %v", s, m)
		}
		s, m, _, _ = reviewer.do("POST", "/v1/reviews/"+first+"/reject", map[string]any{"reason": "add a test case first"})
		if s != 200 || m["status"] != "rejected" || m["decidedBy"] != "rae" || m["reason"] != "add a test case first" {
			t.Fatalf("reject: %d %v", s, m)
		}
		if s, m, _, _ := reviewer.do("POST", "/v1/reviews/"+first+"/approve", nil); s != 409 {
			t.Errorf("a decided review cannot be decided again: %d %v", s, m)
		}

		// A new request; changing the draft makes it outdated.
		_, m, _, _ = publisher.do("POST", "/v1/policies/"+id+"/publish", nil)
		second := fmt.Sprint(m["id"])
		_, d, _, _ := author.do("GET", "/v1/policies/"+id+"/draft", nil)
		changed := d["document"].(map[string]any)
		changed["description"] = "Block risky tool calls"
		if s, m, _, _ := author.do("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": changed, "revision": d["revision"]}); s != 200 {
			t.Fatalf("save: %d %v", s, m)
		}
		if _, m, _, _ := reviewer.do("GET", "/v1/reviews/"+second, nil); m["status"] != "outdated" || !strings.Contains(fmt.Sprint(m["reason"]), "the draft was changed") {
			t.Errorf("a review of a draft that changed: %v", m)
		}
		if s, m, _, _ := reviewer.do("POST", "/v1/reviews/"+second+"/approve", nil); s != 409 {
			t.Errorf("an outdated review cannot be approved: %d %v", s, m)
		}

		// The third request is withdrawn by the requester only.
		_, m, _, _ = publisher.do("POST", "/v1/policies/"+id+"/publish", nil)
		third := fmt.Sprint(m["id"])
		if s, m, _, _ := c.as(iss, "pat", "publisher").do("POST", "/v1/reviews/"+third+"/withdraw", nil); s != 403 || !strings.Contains(fmt.Sprint(m), "only sam") {
			t.Errorf("someone else withdraws: %d %v", s, m)
		}
		if s, m, _, _ := publisher.do("POST", "/v1/reviews/"+third+"/withdraw", nil); s != 200 || m["status"] != "withdrawn" {
			t.Errorf("withdraw: %d %v", s, m)
		}

		// The fourth is approved by a second person: now it is published.
		_, m, _, _ = publisher.do("POST", "/v1/policies/"+id+"/publish", nil)
		fourth := fmt.Sprint(m["id"])
		s, m, _, raw = reviewer.do("POST", "/v1/reviews/"+fourth+"/approve", map[string]any{"reason": "looks right"})
		if s != 200 || m["review"].(map[string]any)["status"] != "approved" || m["version"].(map[string]any)["version"] != float64(1) {
			t.Fatalf("approve: %d %v", s, m)
		}
		conforms(t, "outcome", api+"ReviewOutcome", raw)
		if b := bundleOf(t, viewer, "dev"); b.status != 200 || b.versions[id] != 1 {
			t.Fatalf("the approval published the draft: %+v", b)
		}

		// Promotion: the same, and the requester of the publish may be the
		// second person here, because someone else asks.
		s, m, _, _ = c.as(iss, "pat", "publisher").do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": 1, "environment": "prod"})
		if s != 202 || m["kind"] != "promote" || m["environment"] != "prod" || m["version"] != float64(1) {
			t.Fatalf("a promotion must wait for review: %d %v", s, m)
		}
		promotion := fmt.Sprint(m["id"])
		if b := bundleOf(t, viewer, "prod"); b.status != 404 {
			t.Fatalf("nothing is promoted before the approval: %d", b.status)
		}
		if s, m, _, _ := c.as(iss, "pat", "publisher", "reviewer").do("POST", "/v1/reviews/"+promotion+"/approve", nil); s != 403 {
			t.Errorf("the requester of a promotion must not approve it: %d %v", s, m)
		}
		if s, m, _, _ := publisher.do("POST", "/v1/reviews/"+promotion+"/approve", nil); s != 200 || m["promotion"].(map[string]any)["environment"] != "prod" {
			t.Fatalf("approve the promotion: %d %v", s, m)
		}
		if b := bundleOf(t, viewer, "prod"); b.status != 200 || b.versions[id] != 1 {
			t.Fatalf("the approval promoted the version: %+v", b)
		}
		// Promoting what is already active needs no review.
		if s, m, _, _ := publisher.do("POST", "/v1/policies/"+id+"/promote", map[string]any{"version": 1, "environment": "prod"}); s != 200 {
			t.Errorf("already active: %d %v", s, m)
		}

		// The list, and the whole story in the audit log.
		s, m, _, raw = reviewer.do("GET", "/v1/reviews?policy="+id, nil)
		if s != 200 || len(m["reviews"].([]any)) != 5 || m["required"] != true {
			t.Errorf("reviews: %d %v", s, m)
		}
		conforms(t, "reviews", "studio-api.openapi.yaml#/paths/~1v1~1reviews/get/responses/200/content/application~1json/schema", raw)
		if _, m, _, _ := reviewer.do("GET", "/v1/reviews?status=pending", nil); len(m["reviews"].([]any)) != 0 {
			t.Errorf("nothing is pending at the end: %v", m)
		}
		want := []string{
			"policy.create by dana",
			"review.request by sam", "review.reject by rae",
			"review.request by sam", "review.outdated by dana", "draft.save by dana",
			"review.request by sam", "review.withdraw by sam",
			"review.request by sam", "policy.publish by rae", "review.approve by rae",
			"review.request by pat", "policy.promote by sam", "review.approve by sam",
		}
		if got := auditActions(t, reviewer, id); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("audit log:\n got %v\nwant %v", got, want)
		}
		// The publish entry names both people.
		_, m, _, _ = reviewer.do("GET", "/v1/audit?policy="+id, nil)
		for _, e := range m["entries"].([]any) {
			e := e.(map[string]any)
			if d := e["details"].(map[string]any); e["action"] == ActionPublish && (d["requestedBy"] != "sam" || d["approvedBy"] != "rae" || d["review"] == nil) {
				t.Errorf("the publish entry: %v", d)
			}
		}
	})
}

// A draft that could not be published is not sent to review, and one that
// stopped being publishable is not published by an approval.
func TestReviewChecksTheChange(t *testing.T) {
	iss, c := reviewStudio(t, NewMemoryStore())
	author, publisher, reviewer := c.as(iss, "dana", "author"), c.as(iss, "sam", "publisher"), c.as(iss, "rae", "reviewer")
	doc := example(t, "guardrail-agent-tool.yaml")
	delete(doc, "version")
	id := doc["id"].(string)
	doc["default"] = map[string]any{"outcome": "NOT_AN_OUTCOME"}
	if s, m, _, _ := author.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
		t.Fatalf("create: %d %v", s, m)
	}
	if s, m, _, _ := publisher.do("POST", "/v1/policies/"+id+"/publish", nil); s != 422 {
		t.Fatalf("an invalid draft is not sent to review: %d %v", s, m)
	}
	if _, m, _, _ := reviewer.do("GET", "/v1/reviews", nil); len(m["reviews"].([]any)) != 0 {
		t.Errorf("no review was stored: %v", m)
	}
	doc["default"] = map[string]any{"outcome": "ALLOW"}
	if s, m, _, _ := author.do("PUT", "/v1/policies/"+id+"/draft", map[string]any{"document": doc, "revision": 1}); s != 200 {
		t.Fatalf("save: %d %v", s, m)
	}
	_, m, _, _ := publisher.do("POST", "/v1/policies/"+id+"/publish", nil)
	review := fmt.Sprint(m["id"])
	// A saved test case that fails is added after the request.
	tests := map[string]any{"tests": []any{map[string]any{"name": "email is allowed", "input": map[string]any{"tool": "send_email", "recipientDomain": "external.com"}, "expect": map[string]any{"outcome": "ALLOW"}}}}
	if s, m, _, _ := author.do("PUT", "/v1/policies/"+id+"/tests", tests); s != 200 {
		t.Fatalf("tests: %d %v", s, m)
	}
	if s, m, _, _ := reviewer.do("POST", "/v1/reviews/"+review+"/approve", nil); s != 422 || code(m) != CodeTestsFailed {
		t.Fatalf("an approval makes the checks again: %d %v", s, m)
	}
	if _, m, _, _ := reviewer.do("GET", "/v1/reviews/"+review, nil); m["status"] != "pending" {
		t.Errorf("the review keeps waiting: %v", m)
	}
}

// Review needs people who can be told apart, and a namespace can require
// it for itself.
func TestReviewConfiguration(t *testing.T) {
	if _, err := newStudioErr(t, "PM_STUDIO_REVIEW_REQUIRED=true"); err == nil || !strings.Contains(err.Error(), "needs studio.auth.mode oidc") {
		t.Errorf("review with a shared token: %v", err)
	}
	file := strings.TrimPrefix(withNamespaces(t), "PM_STUDIO_NAMESPACES_FILE=")
	appendFile(t, file, "    review: required\n") // the last namespace, pricing
	if _, err := newStudioErr(t, "PM_STUDIO_NAMESPACES_FILE="+file); err == nil || !strings.Contains(err.Error(), "needs studio.auth.mode oidc") {
		t.Errorf("a namespace that requires review, with a shared token: %v", err)
	}
	iss, c := newOIDCStudio(t, "PM_STUDIO_NAMESPACES_FILE="+file)
	admin := c.as(iss, "ada", "admin")
	for name, tc := range map[string]struct {
		namespace string
		want      int
	}{"reviewed": {"pricing", 202}, "free": {"", 201}} {
		doc := example(t, "guardrail-agent-tool.yaml")
		delete(doc, "version")
		doc["id"] = name
		if tc.namespace != "" {
			doc["namespace"] = tc.namespace
		}
		if s, m, _, _ := admin.do("POST", "/v1/policies", map[string]any{"document": doc}); s != 201 {
			t.Fatalf("create %s: %d %v", name, s, m)
		}
		if s, m, _, _ := admin.do("POST", "/v1/policies/"+name+"/publish", nil); s != tc.want {
			t.Errorf("publish %s: %d, want %d: %v", name, s, tc.want, m)
		}
	}
	// A reviewer of another namespace does not reach the review.
	if s, m, _, _ := c.as(iss, "rae", "reviewer@security").do("POST", "/v1/reviews/1/approve", nil); s != 403 || !strings.Contains(fmt.Sprint(m), "in namespace 'pricing'") {
		t.Errorf("a reviewer of security: %d %v", s, m)
	}
	if s, m, _, _ := c.as(iss, "rae", "reviewer@pricing").do("POST", "/v1/reviews/1/approve", nil); s != 200 {
		t.Errorf("a reviewer of pricing: %d %v", s, m)
	}
}
