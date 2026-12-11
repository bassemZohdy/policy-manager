package cli_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bassemZohdy/policy-manager/cli"
	"github.com/bassemZohdy/policy-manager/config"
	studio "github.com/bassemZohdy/policy-manager/studio-api"
)

// A policy that takes its rules from maintenance-window, so that the
// order of publishing matters.
const releaseGate = `id: release-gate
scope: { kind: deployment }
inputSchema:
  type: object
  required: [hourUtc]
  properties:
    hourUtc: { type: integer, minimum: 0, maximum: 23 }
language: cel@1
outcomeType: { kind: enum, values: [HOLD] }
body:
  kind: ruleSet
  combinator: first-match
  rules:
    - { kind: policy, id: freeze, policy: maintenance-window, use: rules }
default: none
onIndeterminate: { outcome: HOLD, reason: "Cannot tell, holding" }
mode: enforce
`

func TestSync(t *testing.T) {
	cfg, err := config.Load(config.Studio, config.Source{Env: []string{"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_TOKEN=" + token, "PM_STUDIO_INTERFACES_LISTEN=127.0.0.1:0"}})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := studio.New(context.Background(), cfg, studio.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(rt.Handler())
	defer srv.Close()
	env := map[string]string{cli.EnvStudioURL: srv.URL, cli.EnvStudioToken: token}
	get := func(path string) map[string]any {
		t.Helper()
		req, _ := http.NewRequest("GET", srv.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var m map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&m); err != nil || resp.StatusCode != 200 {
			t.Fatalf("GET %s: %d %v", path, resp.StatusCode, err)
		}
		return m
	}
	audit := func() []any { return get("/v1/audit")["entries"].([]any) }

	// The checkout. The file that refers to the other sorts first, and
	// lives in another directory.
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "a-gates"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".github"), 0o700); err != nil {
		t.Fatal(err)
	}
	window := example(t, "valid/single-rule-no-default.yaml")
	write(t, dir, "window.yaml", window)
	write(t, dir, "window.tests.yaml", tests)
	write(t, filepath.Join(dir, "a-gates"), "release.yaml", releaseGate)
	write(t, filepath.Join(dir, ".github"), "workflow.yaml", "on: push\n") // not a policy, and not looked at

	if code, _, errOut := run(t, nil, "sync", dir); code != cli.ExitError || !strings.Contains(errOut, cli.EnvStudioURL) {
		t.Errorf("no Studio: %d %s", code, errOut)
	}
	if code, _, _ := run(t, env, "sync"); code != cli.ExitError {
		t.Errorf("no directory: %d", code)
	}
	if code, _, errOut := run(t, env, "sync", filepath.Join(dir, "window.yaml")); code != cli.ExitError || !strings.Contains(errOut, "pm publish") {
		t.Errorf("a file: %d %s", code, errOut)
	}

	// A dry run shows what would happen and changes nothing.
	code, out, errOut := run(t, env, "sync", "--dry-run", dir)
	if code != cli.ExitOK || !strings.Contains(out, "maintenance-window is new") || !strings.Contains(out, "release-gate is new") || !strings.Contains(out, "nothing was changed") {
		t.Fatalf("dry run: %d %s %s", code, out, errOut)
	}
	if n := len(get("/v1/policies")["policies"].([]any)); n != 0 || len(audit()) != 0 {
		t.Fatalf("a dry run must change nothing: %d policies, %d audit entries", n, len(audit()))
	}

	// The real run publishes both, the referenced one first.
	code, out, errOut = run(t, env, "sync", "--note", "release 7", dir)
	if code != cli.ExitOK || !strings.Contains(out, "2 policies, 2 brought into Studio") {
		t.Fatalf("sync: %d %s %s", code, out, errOut)
	}
	if w, g := strings.Index(out, "maintenance-window is new"), strings.Index(out, "release-gate is new"); w < 0 || g < w {
		t.Errorf("a policy is published after the one it refers to:\n%s", out)
	}
	notes := 0
	for _, e := range audit() {
		entry := e.(map[string]any)
		if details, _ := entry["details"].(map[string]any); entry["action"] == "policy.publish" && details["comment"] == "release 7" {
			notes++
		}
	}
	if notes != 2 {
		t.Errorf("the note belongs in the audit entry of each publish: %d of 2\n%v", notes, audit())
	}
	if saved := get("/v1/policies/maintenance-window/tests")["tests"].([]any); len(saved) != 3 {
		t.Errorf("the test cases are saved with the policy: %d", len(saved))
	}

	// Run again: nothing to do, and nothing written.
	before := len(audit())
	code, out, _ = run(t, env, "sync", dir)
	if code != cli.ExitOK || !strings.Contains(out, "2 policies, nothing to do") || !strings.Contains(out, "maintenance-window is unchanged at version 1") {
		t.Fatalf("second run: %d %s", code, out)
	}
	if len(audit()) != before {
		t.Errorf("a second run must write nothing: %d audit entries, then %d", before, len(audit()))
	}

	// A change is shown as a diff and becomes version 2; the other policy is left alone.
	write(t, dir, "window.yaml", strings.Replace(window, "input.hourUtc >= 22", "input.hourUtc >= 21", 1))
	code, out, _ = run(t, env, "sync", "--dry-run", dir)
	if code != cli.ExitOK || !strings.Contains(out, "maintenance-window differs from Studio (version 1)") || !strings.Contains(out, "~ /body/when") || !strings.Contains(out, "2 policies, 1 to bring into Studio") {
		t.Fatalf("dry run of a change: %d %s", code, out)
	}
	code, out, _ = run(t, env, "sync", "--json", dir)
	var report struct {
		Policies []struct {
			ID, Action string
			Version    int
			Changes    []any
		}
	}
	if err := json.Unmarshal([]byte(out), &report); err != nil || code != cli.ExitOK || len(report.Policies) != 2 {
		t.Fatalf("json: %d %v %s", code, err, out)
	}
	for _, p := range report.Policies {
		switch p.ID {
		case "maintenance-window":
			if p.Action != "published" || p.Version != 2 || len(p.Changes) != 1 {
				t.Errorf("the changed policy: %+v", p)
			}
		case "release-gate":
			if p.Action != "unchanged" || p.Version != 1 {
				t.Errorf("the other policy: %+v", p)
			}
		}
	}

	// Only the test cases changed: they are replaced, and no version is made.
	write(t, dir, "window.tests.yaml", strings.Replace(tests, "hourUtc: 12", "hourUtc: 13", 1))
	code, out, _ = run(t, env, "sync", dir)
	if code != cli.ExitOK || !strings.Contains(out, "its test cases differ") || !strings.Contains(out, "test cases replaced") {
		t.Fatalf("test cases only: %d %s", code, out)
	}
	if v := get("/v1/policies/maintenance-window")["latestVersion"]; v != float64(2) {
		t.Errorf("new test cases are not a new version: %v", v)
	}
	if code, out, _ = run(t, env, "sync", dir); code != cli.ExitOK || !strings.Contains(out, "nothing to do") {
		t.Fatalf("after the test cases: %d %s", code, out)
	}

	// A failing test case anywhere stops the whole run before anything is sent.
	write(t, filepath.Join(dir, "a-gates"), "release.yaml", strings.Replace(releaseGate, "Cannot tell, holding", "Cannot tell", 1))
	write(t, dir, "window.yaml", strings.Replace(window, "input.hourUtc >= 22 || ", "", 1))
	before = len(audit())
	code, out, _ = run(t, env, "sync", dir)
	if code != cli.ExitFailed || !strings.Contains(out, "FAIL night is frozen") || !strings.Contains(out, "nothing was sent to Studio") {
		t.Fatalf("a failing case: %d %s", code, out)
	}
	if len(audit()) != before {
		t.Error("the valid change of the other file must not have been published either")
	}
	write(t, dir, "window.yaml", window)

	// A draft somebody saved in Studio is replaced, and the run says so.
	draft := get("/v1/policies/release-gate/draft")
	body, _ := json.Marshal(map[string]any{"revision": 0, "document": json.RawMessage(strings.Replace(string(mustJSON(t, draft["document"])), "Cannot tell, holding", "Edited in the UI", 1))})
	req, _ := http.NewRequest("PUT", srv.URL+"/v1/policies/release-gate/draft", strings.NewReader(string(body)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("saving a draft: %v %v", resp, err)
	}
	code, out, _ = run(t, env, "sync", dir)
	if code != cli.ExitOK || !strings.Contains(out, "replaces a draft that somebody saved in Studio") || !strings.Contains(out, "published as version 2") {
		t.Fatalf("a draft in Studio: %d %s", code, out)
	}

	// What Studio has and the directory does not is reported and left alone.
	if err := os.Remove(filepath.Join(dir, "a-gates", "release.yaml")); err != nil {
		t.Fatal(err)
	}
	code, out, _ = run(t, env, "sync", dir)
	if code != cli.ExitOK || !strings.Contains(out, "release-gate is in Studio and not in") || !strings.Contains(out, "1 policies, nothing to do") {
		t.Fatalf("a policy that left the directory: %d %s", code, out)
	}
	// A policy that refers to one that is only in Studio is checked against Studio's.
	write(t, dir, "other-gate.yaml", strings.Replace(releaseGate, "id: release-gate", "id: other-gate", 1))
	write(t, dir, "third-gate.yaml", strings.Replace(strings.Replace(releaseGate, "id: release-gate", "id: third-gate", 1), "policy: maintenance-window", "policy: release-gate", 1))
	if code, out, errOut = run(t, env, "sync", dir); code != cli.ExitOK || !strings.Contains(out, "3 policies, 2 brought into Studio") {
		t.Fatalf("a reference to a policy that is only in Studio: %d %s %s", code, out, errOut)
	}

	// Files that are not policies stop the run: nothing is passed over in silence.
	stray := write(t, dir, "notes.yaml", "todo: write more policies\n")
	if code, _, errOut := run(t, env, "sync", dir); code != cli.ExitError || !strings.Contains(errOut, "not a policy document") {
		t.Errorf("a stray file: %d %s", code, errOut)
	}
	write(t, dir, "notes.yaml", window)
	if code, _, errOut := run(t, env, "sync", dir); code != cli.ExitError || !strings.Contains(errOut, "both define policy maintenance-window") {
		t.Errorf("one id twice: %d %s", code, errOut)
	}
	os.Remove(stray)
	// An invalid policy is reported with its findings.
	write(t, dir, "bad.yaml", example(t, "invalid/duplicate-rule-ids.yaml"))
	if code, out, _ := run(t, env, "sync", dir); code != cli.ExitFailed || !strings.Contains(out, "bad.yaml: invalid") {
		t.Errorf("an invalid policy: %d %s", code, out)
	}
	if code, _, errOut := run(t, env, "sync", t.TempDir()); code != cli.ExitError || !strings.Contains(errOut, "no policy files") {
		t.Errorf("an empty directory: %d %s", code, errOut)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// In a Git checkout the commit is the note, and uncommitted changes are
// not passed off as the commit.
func TestSyncNotesTheCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	cfg, err := config.Load(config.Studio, config.Source{Env: []string{"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_TOKEN=" + token, "PM_STUDIO_INTERFACES_LISTEN=127.0.0.1:0"}})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := studio.New(context.Background(), cfg, studio.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(rt.Handler())
	defer srv.Close()
	env := map[string]string{cli.EnvStudioURL: srv.URL, cli.EnvStudioToken: token}

	repo := t.TempDir()
	dir := filepath.Join(repo, "policies")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	window := example(t, "valid/single-rule-no-default.yaml")
	write(t, dir, "window.yaml", window)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("add", ".")
	git("commit", "-q", "-m", "Freeze deployments at night")
	head := git("rev-parse", "HEAD")

	code, out, errOut := run(t, env, "sync", "--json", dir)
	if code != cli.ExitOK || !strings.Contains(out, `"note": "commit `+head+` Freeze deployments at night"`) {
		t.Fatalf("the commit is the note: %d %s %s", code, out, errOut)
	}
	write(t, dir, "window.yaml", strings.Replace(window, ">= 22", ">= 21", 1))
	code, out, _ = run(t, env, "sync", "--json", dir)
	if code != cli.ExitOK || !strings.Contains(out, "Freeze deployments at night (with changes that are not committed)") {
		t.Fatalf("uncommitted changes are named: %d %s", code, out)
	}
	if code, out, _ = run(t, env, "sync", "--json", "--note", "by hand", dir); code != cli.ExitOK || !strings.Contains(out, `"note": "by hand"`) {
		t.Fatalf("a note that is given wins: %d %s", code, out)
	}
}
