package e2e

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/cli"
	"github.com/bassemZohdy/policy-manager/core/authn/authntest"
	"github.com/bassemZohdy/policy-manager/spec"
	"github.com/bassemZohdy/policy-manager/verdict"
)

// FR-6.7: a directory of policy files is brought into Studio by one
// command, and that command meets the same gates as a person: where review
// is required, what it sends waits for a reviewer and is not live before.
func TestGitOpsSyncGoesThroughReview(t *testing.T) {
	const audience = "policy-studio"
	iss := authntest.New(audience)
	defer iss.Close()
	st := startStudio(t, nil,
		"PM_STUDIO_AUTH_MODE=oidc", "PM_STUDIO_AUTH_OIDC_ISSUER="+iss.URL, "PM_STUDIO_AUTH_OIDC_AUDIENCE="+audience, "PM_STUDIO_REVIEW_REQUIRED=true")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st.Shutdown(ctx)
	}()
	studioURL := "http://" + st.Addr()
	vd := startVerdict(t, studioURL+"/v1/bundles/latest")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		vd.Shutdown(ctx)
	}()
	decide := func(hour int) (int, map[string]any) {
		return call(t, "POST", "http://"+vd.Addr(verdict.InterfaceHTTP)+"/v1/decide", "", map[string]any{"policy": "maintenance-window", "input": map[string]any{"hourUtc": hour}})
	}

	// The pipeline has its own identity, which may write and ask to publish.
	pipeline := iss.Token("ci-pipeline", map[string]any{"roles": []any{"author", "publisher"}})
	reviewer := iss.Token("rae", map[string]any{"roles": []any{"reviewer"}})
	sync := func(args ...string) (int, string) {
		t.Helper()
		var out, errOut bytes.Buffer
		env := map[string]string{cli.EnvStudioURL: studioURL, cli.EnvStudioToken: pipeline}
		code := cli.Run(append([]string{"sync", "--note", "commit 4f2a Freeze at night"}, args...), &out, &errOut, func(k string) string { return env[k] })
		return code, out.String() + errOut.String()
	}
	pending := func() []any {
		t.Helper()
		s, m := call(t, "GET", studioURL+"/v1/reviews?status=pending", reviewer, nil)
		if s != 200 {
			t.Fatalf("reviews: %d %v", s, m)
		}
		return m["reviews"].([]any)
	}

	dir := t.TempDir()
	raw, err := spec.Files.ReadFile("examples/valid/single-rule-no-default.yaml")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "window.yaml")
	save := func(content string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	save(string(raw))

	// The first run stores a request; nothing is live.
	code, out := sync(dir)
	if code != cli.ExitOK || !strings.Contains(out, "not live yet: review 1 asks to publish it") {
		t.Fatalf("the sync must end in a review: %d %s", code, out)
	}
	list := pending()
	if len(list) != 1 || list[0].(map[string]any)["comment"] != "commit 4f2a Freeze at night" || list[0].(map[string]any)["requestedBy"] != "ci-pipeline" {
		t.Fatalf("the reviewer sees who asks and which commit: %v", list)
	}
	if s, m := decide(23); s == 200 {
		t.Fatalf("nothing may be live before the approval: %v", m)
	}
	// Run again while it waits: no second request.
	code, out = sync(dir)
	if code != cli.ExitOK || !strings.Contains(out, "review 1 asks to publish it and waits for a reviewer") || !strings.Contains(out, "nothing to do") || len(pending()) != 1 {
		t.Fatalf("a second run while the review waits: %d %s (%d pending)", code, out, len(pending()))
	}
	// The pipeline cannot approve what it asked for.
	if s, m := call(t, "POST", studioURL+"/v1/reviews/1/approve", pipeline, nil); s != 403 {
		t.Fatalf("the pipeline approved its own request: %d %v", s, m)
	}
	// A person approves; the runtime decides with it.
	if s, m := call(t, "POST", studioURL+"/v1/reviews/1/approve", reviewer, nil); s != 200 && s != 201 {
		t.Fatalf("approve: %d %v", s, m)
	}
	eventually(t, "the approved policy on the runtime", func() bool {
		s, m := decide(23)
		return s == 200 && m["outcome"] == "HOLD"
	})
	if code, out = sync(dir); code != cli.ExitOK || !strings.Contains(out, "maintenance-window is unchanged at version 1") || !strings.Contains(out, "nothing to do") {
		t.Fatalf("after the approval there is nothing to do: %d %s", code, out)
	}

	// The next commit asks again; a commit on top of it replaces the request.
	save(strings.Replace(string(raw), ">= 22", ">= 21", 1))
	if code, out = sync(dir); code != cli.ExitOK || !strings.Contains(out, "review 2 asks") {
		t.Fatalf("a change: %d %s", code, out)
	}
	save(strings.Replace(string(raw), ">= 22", ">= 20", 1))
	if code, out = sync(dir); code != cli.ExitOK || !strings.Contains(out, "review 3 asks") {
		t.Fatalf("a change on top: %d %s", code, out)
	}
	list = pending()
	if len(list) != 1 || fmt.Sprint(list[0].(map[string]any)["id"]) != "3" {
		t.Fatalf("only the newest request waits: %v", list)
	}
	// Version 1 still answers: 21:00 is not frozen yet.
	if s, m := decide(21); s != 200 || m["status"] != "NOT_APPLICABLE" {
		t.Fatalf("an unapproved change must not be live: %d %v", s, m)
	}
}
