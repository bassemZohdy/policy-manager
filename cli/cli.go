// Package cli is the Policy Manager command line (FR-6.1). It validates and
// tests policy files with the same Core that Studio and Verdict run, so a
// file that passes here passes there, and it publishes through the Studio
// API.
package cli

import (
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
	"github.com/bassemZohdy/policy-manager/studioclient"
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
  pm publish  [--tests FILE] [--note TEXT] [--studio URL] POLICY
  pm sync     [--dry-run] [--note TEXT] [--json] [--studio URL] DIRECTORY
  pm promote  --policy ID --version N --to ENVIRONMENT [--studio URL]
  pm keygen   --out FILE
  pm version

A policy file is YAML or JSON. The test cases of policy.yaml are read from
policy.tests.yaml beside it unless --tests names another file.

In diff, OLD and NEW are files, or studio:ID@VERSION and studio:ID@draft to
read a published version or the draft from Studio.

sync brings every policy file under DIRECTORY into Studio: it validates and
tests them all, shows what differs from Studio, and publishes what differs.
Run again, it changes nothing. In a Git checkout the commit is the note.

publish makes the new version active in Studio's first environment, or asks
for a review where Studio requires one. promote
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
	// lookup finds the policy a reference in file stands for. nil: among
	// the policy files next to file.
	lookup func(file, id string) map[string]any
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
		"validate": a.validate, "test": a.test, "diff": a.diff, "publish": a.publish, "sync": a.sync, "promote": a.promote, "keygen": a.keygen,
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
	lookup := a.lookup
	if lookup == nil {
		lookup = siblingPolicy
	}
	linker := &core.Linker{Engines: a.engines, Lookup: func(id string) (map[string]any, error) { return lookup(file, id), nil }}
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
func (a *app) document(ref string, studio *studioclient.Client) (map[string]any, error) {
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
	if err := ready(studio); err != nil {
		return nil, err
	}
	path := "/v1/policies/" + url.PathEscape(id) + "/versions/" + url.PathEscape(version)
	if version == "draft" {
		path = "/v1/policies/" + url.PathEscape(id) + "/draft"
	}
	var view struct {
		Document json.RawMessage `json:"document"`
	}
	if _, err := studio.Call(http.MethodGet, path, nil, &view); err != nil {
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
	note := fs.String("note", "", "a `comment` for the audit log and for the reviewer")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if fs.NArg() != 1 {
		return usageError{"name one policy file"}
	}
	studio := a.studio(*studioURL)
	if err := ready(studio); err != nil {
		return err
	}
	// Fail here, before anything is sent: the same checks Studio will run.
	c, rawTests, _, err := a.runTests(fs.Arg(0), *tests, false)
	if err != nil {
		return err
	}
	id, _ := c.doc["id"].(string)
	res, err := studio.Apply(c.doc, rawTests, *note)
	if err != nil {
		if se, ok := studioclient.Refused(err); ok {
			fmt.Fprintf(a.out, "%s: not published: %s\n", c.file, se.Message)
			return errFailed
		}
		return err
	}
	switch res.Action {
	case studioclient.Published:
		fmt.Fprintf(a.out, "%s: published %s version %d in bundle %s\n", c.file, id, res.Version, res.Bundle)
	case studioclient.InReview:
		fmt.Fprintf(a.out, "%s: %s is not live yet: review %d asks to publish it and waits for a reviewer\n", c.file, id, res.Review)
	case studioclient.Waiting:
		fmt.Fprintf(a.out, "%s: unchanged, review %d already asks to publish %s and waits for a reviewer\n", c.file, res.Review, id)
	default:
		fmt.Fprintf(a.out, "%s: unchanged, %s is at version %d\n", c.file, id, res.Version)
	}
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
	if err := ready(studio); err != nil {
		return err
	}
	var out struct {
		Bundle string `json:"bundle"`
	}
	if _, err := studio.Call(http.MethodPost, "/v1/policies/"+*policy+"/promote", map[string]any{"version": *version, "environment": *to}, &out); err != nil {
		var se *studioclient.Error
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

func (a *app) studio(flagURL string) *studioclient.Client {
	base := flagURL
	if base == "" {
		base = a.env(EnvStudioURL)
	}
	return &studioclient.Client{Base: strings.TrimRight(base, "/"), Token: a.env(EnvStudioToken), HTTP: a.http}
}

func ready(s *studioclient.Client) error {
	if s.Base == "" {
		return usageError{"no Studio: pass --studio URL or set " + EnvStudioURL}
	}
	if err := s.CheckBase(); err != nil {
		return usageError{err.Error()}
	}
	return nil
}
