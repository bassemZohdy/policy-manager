// Package studioclient calls Studio's management API on behalf of the
// tools that bring policies into Studio from somewhere else: the command
// line, the GitOps sync (FR-6.7) and the Kubernetes operator (FR-6.8).
//
// They all publish the same way, through the gates every other caller
// meets: Studio validates the draft, runs the saved test cases, and asks
// for a review where one is required. Nothing here goes around Studio.
package studioclient

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/bassemZohdy/policy-manager/core"
)

// Client calls one Studio.
type Client struct {
	Base  string // for example https://studio.internal:8080, without a trailing slash
	Token string // sent as a bearer token when set
	HTTP  *http.Client
}

// Error is an error answer of Studio (spec/error.schema.json).
type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
	// Details are what Studio adds to the message: for an invalid policy
	// its findings, which Call also appends to Message.
	Details map[string]any `json:"details,omitempty"`
}

func (e *Error) Error() string {
	return fmt.Sprintf("Studio answered %d %s: %s", e.Status, e.Code, e.Message)
}

// Refused reports whether err is Studio refusing the content: the policy
// is invalid, a saved test case fails, or the state of the policy does not
// allow the step. Everything else (the network, the token, Studio itself)
// is a failure to ask.
func Refused(err error) (*Error, bool) {
	var se *Error
	if errors.As(err, &se) && (se.Code == "INVALID_POLICY" || se.Code == "TESTS_FAILED" || se.Code == "CONFLICT") {
		return se, true
	}
	return nil, false
}

// CheckBase reports why Base is not the address of a Studio, or nil.
func (c *Client) CheckBase() error {
	u, err := url.Parse(c.Base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%q is not an http or https URL", c.Base)
	}
	return nil
}

// Call sends one request. body is a value to encode or raw JSON. A status
// of 400 or more is returned with an *Error.
func (c *Client) Call(method, path string, body, out any) (int, error) {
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
	base := strings.TrimRight(c.Base, "/")
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		return 0, err
	}
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("Studio at %s: %w", base, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode >= 400 {
		var env struct {
			Error Error `json:"error"`
		}
		if json.Unmarshal(raw, &env) != nil || env.Error.Code == "" {
			env.Error = Error{Code: "UNKNOWN", Message: strings.TrimSpace(string(raw))}
		}
		env.Error.Status = resp.StatusCode
		env.Error.Message += findings(env.Error.Details)
		return resp.StatusCode, &env.Error
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return resp.StatusCode, fmt.Errorf("Studio at %s sent a body that is not the expected JSON: %w", base, err)
		}
	}
	return resp.StatusCode, nil
}

// findings renders the errors Studio found in a policy, so that the
// message says what is wrong and not only how much.
func findings(details map[string]any) string {
	issues, _ := details["issues"].([]any)
	var out []string
	for _, i := range issues {
		issue, _ := i.(map[string]any)
		if issue["severity"] != "error" {
			continue
		}
		text := fmt.Sprint(issue["code"], ": ", issue["message"])
		if path, _ := issue["path"].(string); path != "" {
			text = path + " " + text
		}
		if len(out) == 5 {
			out = append(out, "...")
			break
		}
		out = append(out, text)
	}
	if len(out) == 0 {
		return ""
	}
	return ": " + strings.Join(out, "; ")
}

// State is a policy document compared with what Studio has for its id.
type State struct {
	ID string
	// Exists: Studio knows a policy with this id.
	Exists bool
	// Version is the latest published version, 0 when there is none.
	Version int
	// Revision is the revision of the draft stored in Studio, 0 when
	// there is none.
	Revision int
	// Changes lead from what Studio has (its draft, or else the latest
	// version) to the document. For a new policy there are none.
	Changes []core.Change
	// Review is the pending request to publish the stored draft, 0 when
	// there is none. It is looked up only when the stored draft is the
	// document.
	Review int64
	// TestsDiffer: test cases were given and Studio's are not the same.
	TestsDiffer bool
}

// ReplacesDraft: applying the document overwrites a draft somebody saved
// in Studio that says something else.
func (s *State) ReplacesDraft() bool { return s.Revision > 0 && len(s.Changes) > 0 }

// UpToDate: Studio has published exactly this, and the tests are the same.
func (s *State) UpToDate() bool {
	return s.Exists && s.Revision == 0 && len(s.Changes) == 0 && !s.TestsDiffer
}

// Waiting: this document is in Studio and waits for a reviewer.
func (s *State) Waiting() bool { return s.Exists && len(s.Changes) == 0 && s.Review != 0 }

func policyPath(id string) string { return "/v1/policies/" + url.PathEscape(id) }

type draftView struct {
	Revision       int             `json:"revision"`
	BasedOnVersion int             `json:"basedOnVersion"`
	Document       json.RawMessage `json:"document"`
}

// Compare reads what Studio has for the document's id and says how the
// document differs. tests is the test-cases document as JSON, or nil to
// leave Studio's test cases out of the comparison. It changes nothing.
func (c *Client) Compare(doc map[string]any, tests json.RawMessage) (*State, error) {
	st, _, err := c.compare(doc, tests)
	return st, err
}

func (c *Client) compare(doc map[string]any, tests json.RawMessage) (*State, *draftView, error) {
	id, _ := doc["id"].(string)
	if id == "" {
		return nil, nil, errors.New("the document has no id")
	}
	st := &State{ID: id}
	var draft draftView
	status, err := c.Call(http.MethodGet, policyPath(id)+"/draft", nil, &draft)
	if status == http.StatusNotFound {
		return st, &draft, nil
	}
	if err != nil {
		return nil, nil, err
	}
	st.Exists, st.Version, st.Revision = true, draft.BasedOnVersion, draft.Revision
	current, err := core.ParseDocument("document.json", draft.Document)
	if err != nil {
		return nil, nil, fmt.Errorf("the document Studio has for %s: %w", id, err)
	}
	// The version is assigned by Studio on publish, not written by the author.
	delete(current, "version")
	st.Changes = core.Diff(current, withoutVersion(doc))

	if tests != nil {
		var saved struct {
			Tests json.RawMessage `json:"tests"`
		}
		if _, err := c.Call(http.MethodGet, policyPath(id)+"/tests", nil, &saved); err != nil {
			return nil, nil, err
		}
		same, err := sameTests(saved.Tests, tests)
		if err != nil {
			return nil, nil, err
		}
		st.TestsDiffer = !same
	}
	if st.Revision > 0 && len(st.Changes) == 0 {
		var list struct {
			Reviews []struct {
				ID       int64  `json:"id"`
				Kind     string `json:"kind"`
				Revision int    `json:"revision"`
			} `json:"reviews"`
		}
		if _, err := c.Call(http.MethodGet, "/v1/reviews?status=pending&policy="+url.QueryEscape(id), nil, &list); err != nil {
			return nil, nil, err
		}
		for _, r := range list.Reviews {
			if r.Kind == "publish" && r.Revision == st.Revision {
				st.Review = r.ID
			}
		}
	}
	return st, &draft, nil
}

func withoutVersion(doc map[string]any) map[string]any {
	if _, has := doc["version"]; !has {
		return doc
	}
	out := make(map[string]any, len(doc))
	for k, v := range doc {
		if k != "version" {
			out[k] = v
		}
	}
	return out
}

// sameTests compares two sets of test cases by what they say, not by how
// they are written. saved is the list Studio returns; given is a document
// with a tests list.
func sameTests(saved, given json.RawMessage) (bool, error) {
	if len(saved) == 0 {
		saved = json.RawMessage("[]")
	}
	a, err := core.ParseTestCases("tests.json", append(append([]byte(`{"tests":`), saved...), '}'))
	if err != nil {
		return false, fmt.Errorf("the test cases Studio has: %w", err)
	}
	b, err := core.ParseTestCases("tests.json", given)
	if err != nil {
		return false, err
	}
	x, err := json.Marshal(a)
	if err != nil {
		return false, err
	}
	y, err := json.Marshal(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(x, y), nil
}

// What Apply did.
const (
	Unchanged    = "unchanged"     // Studio has published exactly this
	TestsUpdated = "tests-updated" // only the saved test cases were replaced
	Published    = "published"     // a new version is active in the first environment
	InReview     = "in-review"     // Studio stored a request to publish and waits for a reviewer
	Waiting      = "waiting"       // an earlier request to publish exactly this still waits
)

// Result is what Apply did with one document.
type Result struct {
	Action  string
	State   *State // what Studio had before
	Version int    // Published: the new version; otherwise the latest one
	Bundle  string // Published: the bundle that carries it
	Review  int64  // InReview, Waiting: the request
}

// Apply makes Studio's policy say what the document says, and changes
// nothing when it already does: it saves the draft, replaces the saved
// test cases when they differ, and asks Studio to publish with note as the
// comment. tests is the test-cases document as JSON, or nil to leave
// Studio's alone.
//
// Studio decides what publishing means. Where a review is required the
// result is InReview and nothing is live yet. An error that Refused
// recognises is Studio refusing the content.
func (c *Client) Apply(doc map[string]any, tests json.RawMessage, note string) (*Result, error) {
	doc = withoutVersion(doc)
	st, draft, err := c.compare(doc, tests)
	if err != nil {
		return nil, err
	}
	res := &Result{State: st, Version: st.Version, Review: st.Review}
	base := policyPath(st.ID)
	putTests := func() error {
		if !st.TestsDiffer {
			return nil
		}
		_, err := c.Call(http.MethodPut, base+"/tests", tests, nil)
		return err
	}
	switch {
	case !st.Exists:
		if _, err := c.Call(http.MethodPost, "/v1/policies", map[string]any{"document": doc}, draft); err != nil {
			return nil, err
		}
		if tests != nil {
			if _, err := c.Call(http.MethodPut, base+"/tests", tests, nil); err != nil {
				return nil, err
			}
		}
	case len(st.Changes) > 0:
		if _, err := c.Call(http.MethodPut, base+"/draft", map[string]any{"document": doc, "revision": draft.Revision}, draft); err != nil {
			return nil, err
		}
		if err := putTests(); err != nil {
			return nil, err
		}
	case st.Revision == 0:
		// The document is the latest version already.
		res.Action = Unchanged
		if st.TestsDiffer {
			res.Action = TestsUpdated
		}
		return res, putTests()
	case st.Review != 0:
		res.Action = Waiting
		return res, putTests()
	default:
		// The draft is stored and nobody asked to publish it: an earlier
		// run stopped half way.
		if err := putTests(); err != nil {
			return nil, err
		}
	}
	var raw json.RawMessage
	status, err := c.Call(http.MethodPost, base+"/publish", map[string]any{"revision": draft.Revision, "comment": note}, &raw)
	if err != nil {
		return nil, err
	}
	if status == http.StatusAccepted {
		// Studio stored a request to publish (a review) instead.
		var review struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal(raw, &review); err != nil || review.ID == 0 {
			return nil, fmt.Errorf("Studio accepted the request to publish %s and did not name the review", st.ID)
		}
		res.Action, res.Review = InReview, review.ID
		return res, nil
	}
	var out struct {
		Version int    `json:"version"`
		Bundle  string `json:"bundle"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Version == 0 {
		return nil, fmt.Errorf("Studio published %s and did not name the version", st.ID)
	}
	res.Action, res.Version, res.Bundle = Published, out.Version, out.Bundle
	return res, nil
}
