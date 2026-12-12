package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bassemZohdy/policy-manager/core"
	"github.com/bassemZohdy/policy-manager/studioclient"
)

// maxNote is what Studio accepts as the comment of a publish.
const maxNote = 2000

// synced is one policy file of the checkout.
type synced struct {
	c     *compiled
	id    string
	tests json.RawMessage
	deps  []string // ids of policies of the checkout that this one refers to
	state *studioclient.State
}

// policyFiles lists the policy files under dir: every YAML or JSON file
// that is not a test-cases file. Names that start with a dot are passed
// over, directories included.
func policyFiles(dir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if path != dir && strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		lower := strings.ToLower(name)
		switch filepath.Ext(lower) {
		case ".yaml", ".yml", ".json":
		default:
			return nil
		}
		base := strings.TrimSuffix(lower, filepath.Ext(lower))
		if strings.HasSuffix(base, ".tests") {
			return nil
		}
		files = append(files, path)
		return nil
	})
	sort.Strings(files)
	return files, err
}

// gitNote describes the commit that dir is checked out at, or returns ""
// when dir is not in a Git checkout or there is no git.
func gitNote(dir string) string {
	git := func(args ...string) (string, bool) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err == nil
	}
	commit, ok := git("log", "-1", "--format=%H %s")
	if !ok || commit == "" {
		return ""
	}
	note := "commit " + commit
	// What is published is the files, not the commit: say so when they
	// are not the same thing.
	if dirty, ok := git("status", "--porcelain", "--", "."); ok && dirty != "" {
		note += " (with changes that are not committed)"
	}
	return note
}

func (a *app) sync(args []string) error {
	fl := a.flags("sync")
	dryRun := fl.Bool("dry-run", false, "show what would change and change nothing")
	note := fl.String("note", "", "the `comment` for the audit log and the reviewer (default: the Git commit of DIRECTORY)")
	asJSON := fl.Bool("json", false, "print the result as JSON")
	studioURL := fl.String("studio", "", "the Studio `URL` (default: "+EnvStudioURL+")")
	if err := fl.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if fl.NArg() != 1 {
		return usageError{"name the directory that holds the policy files"}
	}
	dir := fl.Arg(0)
	if info, err := os.Stat(dir); err != nil {
		return err
	} else if !info.IsDir() {
		return usageError{fmt.Sprintf("%s is not a directory; to publish one file use pm publish", dir)}
	}
	studio := a.studio(*studioURL)
	if err := ready(studio); err != nil {
		return err
	}
	if len(*note) > maxNote {
		return usageError{fmt.Sprintf("the note is longer than %d characters", maxNote)}
	}
	say := func(format string, v ...any) {
		if !*asJSON {
			fmt.Fprintf(a.out, format, v...)
		}
	}

	// 1. Read every file. One that is not a policy stops the run: a file
	// that is silently passed over is a policy that is silently not live.
	files, err := policyFiles(dir)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("%s has no policy files (*.yaml, *.yml, *.json)", dir)
	}
	docs := map[string]map[string]any{}
	fileOf := map[string]string{}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		doc, err := core.ParseDocument(file, raw)
		if err != nil {
			return err
		}
		id, _ := doc["id"].(string)
		if id == "" {
			return fmt.Errorf("%s has no id: it is not a policy document, and every YAML or JSON file under %s must be one or a .tests file", file, dir)
		}
		if other, dup := fileOf[id]; dup {
			return fmt.Errorf("%s and %s both define policy %s", other, file, id)
		}
		docs[id], fileOf[id] = doc, file
	}

	// 2. Validate and test them all, before anything is sent. A reference
	// is looked up in the checkout first, then in Studio.
	deps := map[string]map[string]bool{}
	foreign := map[string]map[string]any{}
	var lookupErr error
	a.lookup = func(file, id string) map[string]any {
		if doc, ok := docs[id]; ok {
			if deps[file] == nil {
				deps[file] = map[string]bool{}
			}
			deps[file][id] = true
			return doc
		}
		if doc, ok := foreign[id]; ok {
			return doc
		}
		doc, err := latestInStudio(studio, id)
		if err != nil && lookupErr == nil {
			lookupErr = err
		}
		foreign[id] = doc
		return doc
	}
	defer func() { a.lookup = nil }()
	var all []*synced
	invalid := 0
	for _, file := range files {
		c, tests, _, err := a.runTests(file, "", *asJSON)
		if lookupErr != nil {
			return lookupErr
		}
		if err != nil && !errors.Is(err, errFailed) {
			return err
		}
		if err != nil {
			invalid++
		}
		id, _ := c.doc["id"].(string)
		s := &synced{c: c, id: id, tests: tests}
		for dep := range deps[file] {
			if dep != id {
				s.deps = append(s.deps, dep)
			}
		}
		sort.Strings(s.deps)
		all = append(all, s)
	}
	type entry struct {
		File    string        `json:"file"`
		ID      string        `json:"id"`
		Action  string        `json:"action"`
		Version int           `json:"version,omitempty"`
		Review  int64         `json:"review,omitempty"`
		Bundle  string        `json:"bundle,omitempty"`
		Message string        `json:"message,omitempty"`
		Issues  core.Issues   `json:"issues,omitempty"`
		Changes []core.Change `json:"changes,omitempty"`
	}
	report := struct {
		DryRun   bool     `json:"dryRun"`
		Note     string   `json:"note,omitempty"`
		Policies []entry  `json:"policies"`
		NotHere  []string `json:"notInDirectory"`
	}{DryRun: *dryRun, Policies: []entry{}, NotHere: []string{}}
	if invalid > 0 {
		for _, s := range all {
			e := entry{File: s.c.file, ID: s.id, Action: "checked"}
			if s.c.issues.HasErrors() {
				e.Action, e.Issues = "invalid", s.c.issues
			}
			report.Policies = append(report.Policies, e)
		}
		if *asJSON {
			a.printJSON(report)
		}
		say("%d of %d policy files are invalid or fail a test case: nothing was sent to Studio\n", invalid, len(all))
		return errFailed
	}

	// 3. Compare with Studio.
	for _, s := range all {
		if s.state, err = studio.Compare(s.c.doc, s.tests); err != nil {
			return err
		}
	}
	// Policies Studio has and the directory does not. They are reported
	// and left alone: Studio has no way to retire a policy, and a sync of
	// one directory must not decide about the others.
	var listed struct {
		Policies []struct {
			ID string `json:"id"`
		} `json:"policies"`
	}
	if _, err := studio.Call(http.MethodGet, "/v1/policies", nil, &listed); err != nil {
		return err
	}
	for _, p := range listed.Policies {
		if _, here := docs[p.ID]; !here {
			report.NotHere = append(report.NotHere, p.ID)
		}
	}
	sort.Strings(report.NotHere)

	if *note == "" {
		*note = gitNote(dir)
	}
	if len(*note) > maxNote {
		*note = (*note)[:maxNote]
	}
	report.Note = *note

	// 4. Say what will happen, then do it: a policy after the ones it
	// refers to, so that Studio finds them.
	say("\n")
	pending := 0
	for _, s := range order(all) {
		st := s.state
		e := entry{File: s.c.file, ID: s.id, Version: st.Version, Review: st.Review, Changes: st.Changes}
		switch {
		case !st.Exists:
			e.Action = "create"
			say("%s: %s is new\n", s.c.file, s.id)
		case st.Waiting():
			e.Action = studioclient.Waiting
			say("%s: %s is unchanged; review %d asks to publish it and waits for a reviewer\n", s.c.file, s.id, st.Review)
		case st.UpToDate():
			e.Action = studioclient.Unchanged
			say("%s: %s is unchanged at version %d\n", s.c.file, s.id, st.Version)
		case len(st.Changes) == 0 && st.Revision == 0:
			e.Action = "update-tests"
			say("%s: %s is unchanged at version %d; its test cases differ\n", s.c.file, s.id, st.Version)
		case len(st.Changes) == 0:
			e.Action = "publish"
			say("%s: %s is saved in Studio as a draft and not published\n", s.c.file, s.id)
		default:
			e.Action = "publish"
			was := "never published"
			if st.Version > 0 {
				was = fmt.Sprintf("version %d", st.Version)
			}
			say("%s: %s differs from Studio (%s)\n", s.c.file, s.id, was)
			if st.ReplacesDraft() {
				say("  it replaces a draft that somebody saved in Studio (revision %d)\n", st.Revision)
			}
			say("%s", indent(core.FormatDiff(st.Changes)))
		}
		todo := e.Action == "create" || e.Action == "publish" || e.Action == "update-tests"
		if todo {
			pending++
		}
		if todo && !*dryRun {
			res, err := studio.Apply(s.c.doc, s.tests, *note)
			if se, refused := studioclient.Refused(err); refused {
				e.Action, e.Message = "refused", se.Message
				say("  not published: %s\n", se.Message)
				invalid++
			} else if err != nil {
				// Print what was done so far, then stop.
				report.Policies = append(report.Policies, e)
				if *asJSON {
					a.printJSON(report)
				}
				return err
			} else {
				e.Action, e.Version, e.Review, e.Bundle = res.Action, res.Version, res.Review, res.Bundle
				switch res.Action {
				case studioclient.Published:
					say("  published as version %d in bundle %s\n", res.Version, res.Bundle)
				case studioclient.InReview:
					say("  not live yet: review %d asks to publish it and waits for a reviewer\n", res.Review)
				case studioclient.TestsUpdated:
					say("  test cases replaced\n")
				}
			}
		}
		report.Policies = append(report.Policies, e)
	}
	for _, id := range report.NotHere {
		say("%s is in Studio and not in %s: left alone\n", id, dir)
	}
	if *asJSON {
		a.printJSON(report)
	}
	switch {
	case invalid > 0:
		say("\nStudio refused %d of %d policies\n", invalid, len(all))
		return errFailed
	case pending == 0:
		say("\n%d policies, nothing to do\n", len(all))
	case *dryRun:
		say("\n%d policies, %d to bring into Studio; nothing was changed (--dry-run)\n", len(all), pending)
	default:
		say("\n%d policies, %d brought into Studio\n", len(all), pending)
	}
	return nil
}

// latestInStudio returns the latest published version of a policy that is
// not in the directory, or nil when Studio has none.
func latestInStudio(studio *studioclient.Client, id string) (map[string]any, error) {
	var sum struct {
		LatestVersion int `json:"latestVersion"`
	}
	status, err := studio.Call(http.MethodGet, "/v1/policies/"+url.PathEscape(id), nil, &sum)
	if status == http.StatusNotFound || (err == nil && sum.LatestVersion == 0) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var view struct {
		Document json.RawMessage `json:"document"`
	}
	if _, err := studio.Call(http.MethodGet, fmt.Sprintf("/v1/policies/%s/versions/%d", url.PathEscape(id), sum.LatestVersion), nil, &view); err != nil {
		return nil, err
	}
	return core.ParseDocument("document.json", view.Document)
}

// order sorts policies so that each comes after the ones it refers to,
// and otherwise by file name. A cycle cannot get here: the compiler
// refuses it.
func order(all []*synced) []*synced {
	byID := map[string]*synced{}
	for _, s := range all {
		byID[s.id] = s
	}
	var out []*synced
	seen := map[string]bool{}
	var visit func(s *synced)
	visit = func(s *synced) {
		if seen[s.id] {
			return
		}
		seen[s.id] = true
		for _, dep := range s.deps {
			if d, ok := byID[dep]; ok {
				visit(d)
			}
		}
		out = append(out, s)
	}
	for _, s := range all {
		visit(s)
	}
	return out
}

func indent(text string) string {
	if text == "" {
		return ""
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	return "  " + strings.Join(lines, "\n  ") + "\n"
}
