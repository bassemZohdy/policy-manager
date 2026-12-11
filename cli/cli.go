// Package cli is the Policy Manager command line (FR-6.1). It validates and
// tests policy files with the same Core that Studio and Verdict run, so a
// file that passes here passes there, and it publishes through the Studio
// API.
package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/core/engine"
	"github.com/bassemZohdy/policy-manager/core/registry"
	"github.com/bassemZohdy/policy-manager/core/sign"
)

// Exit codes. They are part of the interface: CI scripts branch on them.
const (
	ExitOK     = 0 // the command did its work and found nothing wrong
	ExitFailed = 1 // the policy is invalid, a test case failed, or the documents differ
	ExitError  = 2 // the command could not do its work: usage, a file, the network, Studio
)

// The environment variables the CLI reads. The token has no flag, so it
// does not show in process lists or shell history.
const (
	EnvStudioURL   = "POLICY_STUDIO_URL"
	EnvStudioToken = "POLICY_STUDIO_TOKEN"
)

const usage = `pm validates, tests, compares and publishes policy files.

Usage:
  pm validate [--json] FILE...
  pm test     [--json] [--tests FILE] POLICY
  pm diff     [--json] OLD NEW
  pm publish  [--tests FILE] [--studio URL] POLICY
  pm promote  --policy ID --version N --to ENVIRONMENT [--studio URL]
  pm keygen   --out FILE
  pm version

A policy file is YAML or JSON. The test cases of policy.yaml are read from
policy.tests.yaml beside it unless --tests names another file.

In diff, OLD and NEW are files, or studio:ID@VERSION and studio:ID@draft to
read a published version or the draft from Studio.

publish makes the new version active in Studio's first environment. promote
makes a published version active in another one; Studio refuses a version
that was never active in the environment before it.

keygen makes a key pair for signing bundles: the private key is written to
FILE for Studio, and the public key is printed for Verdict.

Studio is found through --studio or ` + EnvStudioURL + `, and the token is read
from ` + EnvStudioToken + `.

Exit codes: 0 success; 1 the policy is invalid, a test case failed, or the
documents differ; 2 the command could not run.
`

type app struct {
	out, err io.Writer
	env      func(string) string
	engines  engine.Resolver
	http     *http.Client
}

type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

// errFailed is a check that ran and did not pass. The details are already
// printed.
var errFailed = errors.New("failed")

// Run runs one command and returns its exit code.
func Run(args []string, stdout, stderr io.Writer, env func(string) string) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(stdout, usage)
		if len(args) == 0 {
			return ExitError
		}
		return ExitOK
	}
	a := &app{out: stdout, err: stderr, env: env, http: &http.Client{Timeout: 30 * time.Second}}
	commands := map[string]func([]string) error{
		"validate": a.validate, "test": a.test, "diff": a.diff, "publish": a.publish, "promote": a.promote, "keygen": a.keygen,
		"version": func([]string) error { fmt.Fprintln(stdout, "pm", Version); return nil },
	}
	cmd, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(stderr, "pm: unknown command %q\n\n%s", args[0], usage)
		return ExitError
	}
	if args[0] != "version" && args[0] != "keygen" {
		reg, err := registry.Default()
		if err != nil {
			fmt.Fprintf(stderr, "pm: %v\n", err)
			return ExitError
		}
		a.engines = reg
	}
	err := cmd(args[1:])
	var ue usageError
	switch {
	case err == nil:
		return ExitOK
	case errors.Is(err, errFailed):
		return ExitFailed
	case errors.As(err, &ue):
		fmt.Fprintf(stderr, "pm %s: %s\nRun 'pm help' for usage.\n", args[0], ue.msg)
	case errors.Is(err, flag.ErrHelp):
		return ExitOK
	default:
		fmt.Fprintf(stderr, "pm %s: %v\n", args[0], err)
	}
	return ExitError
}

// Version is the version of the command line, set at build time.
var Version = "dev"

func (a *app) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("pm "+name, flag.ContinueOnError)
	fs.SetOutput(a.err)
	return fs
}

func (a *app) printJSON(v any) {
	enc := json.NewEncoder(a.out)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

// compiled is one policy file, read and compiled.
type compiled struct {
	file   string
	doc    map[string]any
	policy *core.Policy
	issues core.Issues
}

func (a *app) load(file string) (*compiled, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	doc, err := core.ParseDocument(file, raw)
	if err != nil {
		return nil, err
	}
	// A reference to another policy (FR-1.10) is looked up among the policy
	// files next to this one. Studio checks it again, against what is
	// active in the environment.
	linker := &core.Linker{Engines: a.engines, Lookup: func(id string) (map[string]any, error) { return siblingPolicy(file, id), nil }}
	p, issues := linker.Compile(doc)
	if issues == nil {
		issues = core.Issues{}
	}
	return &compiled{file: file, doc: doc, policy: p, issues: issues}, nil
}

// siblingPolicy returns the policy document with the given id from the
// directory of file, or nil. Files that are not policy documents are
// passed over.
func siblingPolicy(file, id string) map[string]any {
	dir := filepath.Dir(file)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".yaml", ".yml", ".json":
		default:
			continue
		}
		if e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		doc, err := core.ParseDocument(e.Name(), raw)
		if err != nil {
			continue
		}
		if got, _ := doc["id"].(string); got == id {
			return doc
		}
	}
	return nil
}

func (a *app) printIssues(c *compiled) {
	for _, i := range c.issues {
		where := c.file
		if i.Path != "" {
			where += ":" + i.Path
		}
		fmt.Fprintf(a.out, "%s: %s %s: %s\n", where, i.Severity, i.Code, i.Message)
	}
}

func (a *app) validate(args []string) error {
	fs := a.flags("validate")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if fs.NArg() == 0 {
		return usageError{"name at least one policy file"}
	}
	type fileResult struct {
		File   string      `json:"file"`
		Valid  bool        `json:"valid"`
		Issues core.Issues `json:"issues"`
	}
	var results []fileResult
	failed := false
	for _, file := range fs.Args() {
		c, err := a.load(file)
		if err != nil {
			return err
		}
		valid := !c.issues.HasErrors()
		failed = failed || !valid
		results = append(results, fileResult{file, valid, c.issues})
		if !*asJSON {
			a.printIssues(c)
			if valid {
				fmt.Fprintf(a.out, "%s: valid\n", file)
			} else {
				fmt.Fprintf(a.out, "%s: invalid\n", file)
			}
		}
	}
	if *asJSON {
		a.printJSON(map[string]any{"valid": !failed, "files": results})
	}
	if failed {
		return errFailed
	}
	return nil
}

// testsFile finds the test cases of a policy file: the named file, or
// NAME.tests.yaml, .yml or .json beside NAME.yaml. It returns "" when the
// policy has none and none was named.
func testsFile(policyFile, named string) (string, error) {
	if named != "" {
		if _, err := os.Stat(named); err != nil {
			return "", err
		}
		return named, nil
	}
	base := strings.TrimSuffix(policyFile, filepath.Ext(policyFile))
	for _, ext := range []string{".tests.yaml", ".tests.yml", ".tests.json"} {
		if _, err := os.Stat(base + ext); err == nil {
			return base + ext, nil
		}
	}
	return "", nil
}

// runTests validates a policy file and runs its test cases. It prints
// findings and failures, and returns errFailed when the policy is invalid
// or a case fails. rawTests is the test-cases document as JSON, or nil.
func (a *app) runTests(policyFile, named string, quiet bool) (c *compiled, rawTests json.RawMessage, rep core.TestReport, err error) {
	if c, err = a.load(policyFile); err != nil {
		return
	}
	if c.issues.HasErrors() {
		if !quiet {
			a.printIssues(c)
			fmt.Fprintf(a.out, "%s: invalid\n", policyFile)
		}
		return c, nil, rep, errFailed
	}
	file, err := testsFile(policyFile, named)
	if err != nil {
		return
	}
	var cases []core.TestCase
	if file != "" {
		raw, rerr := os.ReadFile(file)
		if rerr != nil {
			return c, nil, rep, rerr
		}
		if cases, err = core.ParseTestCases(file, raw); err != nil {
			return
		}
		doc := map[string]any{"tests": []any{}}
		list := make([]any, 0, len(cases))
		for _, tc := range cases {
			list = append(list, map[string]any{"name": tc.Name, "input": tc.Input, "expect": tc.Expect})
		}
		doc["tests"] = list
		if rawTests, err = json.Marshal(doc); err != nil {
			return
		}
	}
	rep = c.policy.RunTests(cases)
	if !quiet {
		for _, r := range rep.Results {
			if r.Passed {
				fmt.Fprintf(a.out, "PASS %s\n", r.Name)
				continue
			}
			fmt.Fprintf(a.out, "FAIL %s\n", r.Name)
			for _, f := range r.Failures {
				fmt.Fprintf(a.out, "     %s\n", f)
			}
		}
		fmt.Fprintf(a.out, "%s: %d test cases, %d failed\n", policyFile, rep.Total, rep.Failed)
	}
	if !rep.Passed {
		err = errFailed
	}
	return
}

func (a *app) test(args []string) error {
	fs := a.flags("test")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	tests := fs.String("tests", "", "the test cases `file` (default: POLICY.tests.yaml beside the policy)")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if fs.NArg() != 1 {
		return usageError{"name one policy file"}
	}
	c, _, rep, err := a.runTests(fs.Arg(0), *tests, *asJSON)
	if err != nil && !errors.Is(err, errFailed) {
		return err
	}
	if *asJSON {
		if c.issues.HasErrors() {
			a.printJSON(map[string]any{"valid": false, "issues": c.issues})
		} else {
			a.printJSON(map[string]any{"valid": true, "report": rep})
		}
	}
	return err
}

// document reads one side of a diff: a file, or studio:ID@REF.
func (a *app) document(ref string, studio *studioClient) (map[string]any, error) {
	rest, ok := strings.CutPrefix(ref, "studio:")
	if !ok {
		raw, err := os.ReadFile(ref)
		if err != nil {
			return nil, err
		}
		return core.ParseDocument(ref, raw)
	}
	id, version, ok := strings.Cut(rest, "@")
	if !ok || id == "" || version == "" {
		return nil, usageError{fmt.Sprintf("%q: write studio:ID@VERSION or studio:ID@draft", ref)}
	}
	if err := studio.ready(); err != nil {
		return nil, err
	}
	path := "/v1/policies/" + url.PathEscape(id) + "/versions/" + url.PathEscape(version)
	if version == "draft" {
		path = "/v1/policies/" + url.PathEscape(id) + "/draft"
	}
	var view struct {
		Document json.RawMessage `json:"document"`
	}
	if _, err := studio.call(http.MethodGet, path, nil, &view); err != nil {
		return nil, err
	}
	return core.ParseDocument("document.json", view.Document)
}

func (a *app) diff(args []string) error {
	fs := a.flags("diff")
	asJSON := fs.Bool("json", false, "print the changes as JSON")
	studioURL := fs.String("studio", "", "the Studio `URL` (default: "+EnvStudioURL+")")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if fs.NArg() != 2 {
		return usageError{"name the old and the new document"}
	}
	studio := a.studio(*studioURL)
	from, err := a.document(fs.Arg(0), studio)
	if err != nil {
		return err
	}
	to, err := a.document(fs.Arg(1), studio)
	if err != nil {
		return err
	}
	// The version is assigned by Studio on publish, not written by the author.
	delete(from, "version")
	delete(to, "version")
	changes := core.Diff(from, to)
	if *asJSON {
		a.printJSON(map[string]any{"changes": changes})
	} else {
		fmt.Fprint(a.out, core.FormatDiff(changes))
	}
	if len(changes) > 0 {
		return errFailed
	}
	return nil
}

func (a *app) publish(args []string) error {
	fs := a.flags("publish")
	tests := fs.String("tests", "", "the test cases `file` (default: POLICY.tests.yaml beside the policy)")
	studioURL := fs.String("studio", "", "the Studio `URL` (default: "+EnvStudioURL+")")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if fs.NArg() != 1 {
		return usageError{"name one policy file"}
	}
	studio := a.studio(*studioURL)
	if err := studio.ready(); err != nil {
		return err
	}
	// Fail here, before anything is sent: the same checks Studio will run.
	c, rawTests, _, err := a.runTests(fs.Arg(0), *tests, false)
	if err != nil {
		return err
	}
	id, _ := c.doc["id"].(string)
	delete(c.doc, "version")
	base := "/v1/policies/" + url.PathEscape(id)

	var draft struct {
		Revision       int             `json:"revision"`
		BasedOnVersion int             `json:"basedOnVersion"`
		Document       json.RawMessage `json:"document"`
	}
	status, err := studio.call(http.MethodGet, base+"/draft", nil, &draft)
	switch {
	case status == http.StatusNotFound:
		if _, err := studio.call(http.MethodPost, "/v1/policies", map[string]any{"document": c.doc}, &draft); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		current, perr := core.ParseDocument("document.json", draft.Document)
		if perr != nil {
			return perr
		}
		delete(current, "version")
		unchanged := len(core.Diff(current, c.doc)) == 0
		if unchanged && draft.Revision == 0 {
			// No stored draft, and the file is the latest version already.
			if rawTests != nil {
				if _, err := studio.call(http.MethodPut, base+"/tests", rawTests, nil); err != nil {
					return err
				}
			}
			fmt.Fprintf(a.out, "%s: unchanged, %s is at version %d\n", c.file, id, draft.BasedOnVersion)
			return nil
		}
		if !unchanged {
			if _, err := studio.call(http.MethodPut, base+"/draft", map[string]any{"document": c.doc, "revision": draft.Revision}, &draft); err != nil {
				return err
			}
		}
	}
	if rawTests != nil {
		if _, err := studio.call(http.MethodPut, base+"/tests", rawTests, nil); err != nil {
			return err
		}
	}
	var version struct {
		Version int    `json:"version"`
		Bundle  string `json:"bundle"`
	}
	if _, err := studio.call(http.MethodPost, base+"/publish", map[string]any{"revision": draft.Revision}, &version); err != nil {
		var se *studioError
		if errors.As(err, &se) && (se.Code == "INVALID_POLICY" || se.Code == "TESTS_FAILED") {
			fmt.Fprintf(a.out, "%s: not published: %s\n", c.file, se.Message)
			return errFailed
		}
		return err
	}
	fmt.Fprintf(a.out, "%s: published %s version %d in bundle %s\n", c.file, id, version.Version, version.Bundle)
	return nil
}

// promote makes a published version active in an environment (ADR-020).
func (a *app) promote(args []string) error {
	fs := a.flags("promote")
	policy := fs.String("policy", "", "the policy id")
	version := fs.Int("version", 0, "the published version to promote")
	to := fs.String("to", "", "the environment to make it active in")
	studioURL := fs.String("studio", "", "the Studio URL")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if *policy == "" || *version < 1 || *to == "" || fs.NArg() != 0 {
		return usageError{"name the policy, the version and the environment: --policy ID --version N --to ENVIRONMENT"}
	}
	studio := a.studio(*studioURL)
	if err := studio.ready(); err != nil {
		return err
	}
	var out struct {
		Bundle string `json:"bundle"`
	}
	if _, err := studio.call(http.MethodPost, "/v1/policies/"+*policy+"/promote", map[string]any{"version": *version, "environment": *to}, &out); err != nil {
		var se *studioError
		if errors.As(err, &se) && se.Code == "CONFLICT" {
			fmt.Fprintf(a.out, "%s: not promoted: %s\n", *policy, se.Message)
			return errFailed
		}
		return err
	}
	fmt.Fprintf(a.out, "%s: version %d is active in %s, bundle %s\n", *policy, *version, *to, out.Bundle)
	return nil
}

// keygen makes the key pair of ADR-018. The private key goes to a file
// that only its owner can read and is never printed.
func (a *app) keygen(args []string) error {
	fs := a.flags("keygen")
	out := fs.String("out", "", "the `file` to write the private key to; it must not exist")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if *out == "" || fs.NArg() != 0 {
		return usageError{"name the file for the private key with --out"}
	}
	private, public, err := sign.GenerateKey()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(private); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "Private key written to %s. Give it to Studio: PM_STUDIO_SIGNING_PRIVATE_KEY_FILE=%s\n", *out, *out)
	fmt.Fprintf(a.out, "Public key, for every Verdict: PM_VERDICT_SYNC_TRUSTED_KEYS=%s\n", public)
	return nil
}

// studioClient calls the Studio management API.
type studioClient struct {
	base, token string
	http        *http.Client
}

// studioError is an error answer of Studio (spec/error.schema.json).
type studioError struct {
	Status  int
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *studioError) Error() string {
	return fmt.Sprintf("Studio answered %d %s: %s", e.Status, e.Code, e.Message)
}

func (a *app) studio(flagURL string) *studioClient {
	base := flagURL
	if base == "" {
		base = a.env(EnvStudioURL)
	}
	return &studioClient{base: strings.TrimRight(base, "/"), token: a.env(EnvStudioToken), http: a.http}
}

func (s *studioClient) ready() error {
	if s.base == "" {
		return usageError{"no Studio: pass --studio URL or set " + EnvStudioURL}
	}
	u, err := url.Parse(s.base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return usageError{fmt.Sprintf("%q is not an http or https URL", s.base)}
	}
	return nil
}

// call sends one request. body is a value to encode or raw JSON. A status
// of 400 or more is returned with a *studioError.
func (s *studioClient) call(method, path string, body, out any) (int, error) {
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case json.RawMessage:
		rd = bytes.NewReader(b)
	default:
		raw, err := json.Marshal(b)
		if err != nil {
			return 0, err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, s.base+path, rd)
	if err != nil {
		return 0, err
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("Studio at %s: %w", s.base, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode >= 400 {
		var env struct {
			Error studioError `json:"error"`
		}
		if json.Unmarshal(raw, &env) != nil || env.Error.Code == "" {
			env.Error = studioError{Code: "UNKNOWN", Message: strings.TrimSpace(string(raw))}
		}
		env.Error.Status = resp.StatusCode
		return resp.StatusCode, &env.Error
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("Studio at %s sent a body that is not the expected JSON: %w", s.base, err)
		}
	}
	return resp.StatusCode, nil
}
