// Package policymanager is the Go client of Verdict, the decision runtime
// of Policy Manager (FR-6.6). It speaks the HTTP decision interface and
// has no dependencies outside the standard library.
//
//	pm, err := policymanager.New("http://127.0.0.1:8080", policymanager.WithAPIKey(key))
//	d, err := pm.Decide(ctx, policymanager.Request{Policy: "refund-approval", Input: input})
//	if err != nil {
//		// No decision. Never treat this as a yes.
//		return deny(err)
//	}
//	if d.Is("APPROVE") { ... }
//
// The one rule of this package: a call returns a Decision only when the
// runtime sent one. Everything else is an *Error: a refused request, a
// timeout, a connection that failed, an answer that is not a decision. An
// error never carries an outcome.
//
// For decisions inside a Go process without a runtime next to it, see
// package embedded of the main module.
package policymanager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Statuses of a decision.
const (
	Fired         = "FIRED"          // the policy decided: Outcome is set
	NotApplicable = "NOT_APPLICABLE" // nothing in the policy applies to this input
	Indeterminate = "INDETERMINATE"  // the policy could not be evaluated and has no failure setting for it
	Escalate      = "ESCALATE"       // the policy hands the decision to a person
)

// Error codes this package adds to the codes of the runtime
// (MALFORMED_REQUEST, UNAUTHENTICATED, POLICY_NOT_FOUND, VERSION_NOT_FOUND,
// REQUEST_TOO_LARGE, NO_BUNDLE, TIMEOUT, INTERNAL, ...).
const (
	CodeTransport   = "TRANSPORT"    // no answer: the connection failed or the deadline passed
	CodeBadResponse = "BAD_RESPONSE" // an answer that is neither a decision nor an error of the runtime
)

// Error is a request that got no decision.
type Error struct {
	Code    string // a code of the runtime's error model, or CodeTransport, CodeBadResponse
	Message string
	Status  int   // the HTTP status, 0 when there was no answer
	Err     error // the cause, for CodeTransport
}

func (e *Error) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("policy manager: %s (HTTP %d): %s", e.Code, e.Status, e.Message)
	}
	return fmt.Sprintf("policy manager: %s: %s", e.Code, e.Message)
}

func (e *Error) Unwrap() error { return e.Err }

// Request is one question.
type Request struct {
	Policy  string         // the policy id
	Version int            // 0: the active version
	Input   map[string]any // the input; nil is sent as an empty object
}

// Decision is the answer of the runtime (the output contract).
type Decision struct {
	Status      string
	Outcome     any // nil unless Status is Fired; a JSON number is a float64
	Reason      string
	Obligations []map[string]any
	Trace       Trace
}

// Trace says which policy answered and how.
type Trace struct {
	Policy  string
	Version int
	Bundle  string
	Mode    string // enforce, advisory or shadow
	// Raw is the whole trace as the runtime sent it, with the evaluated
	// rules and, for an evaluation that failed, the cause.
	Raw map[string]any
}

// Is reports whether the policy decided with exactly this outcome. It is
// false for every status but Fired, so a missing or failed decision never
// equals an outcome.
func (d *Decision) Is(outcome any) bool {
	if d == nil || d.Status != Fired || d.Outcome == nil {
		return false
	}
	a, err1 := json.Marshal(d.Outcome)
	b, err2 := json.Marshal(outcome)
	return err1 == nil && err2 == nil && bytes.Equal(a, b)
}

// Advisory reports whether an advisory version answered: the decision is
// advice, and the policy does not ask the caller to enforce it.
func (d *Decision) Advisory() bool { return d != nil && d.Trace.Mode == "advisory" }

// Result is one entry of a batch: a decision, or the error a single
// request would have got.
type Result struct {
	Decision *Decision
	Err      *Error
}

// Client calls one runtime. It is safe for concurrent use.
type Client struct {
	base   string
	key    string
	client *http.Client
}

// Option configures a Client.
type Option func(*Client)

// WithAPIKey sends the key as a bearer token (interfaces.http.auth.mode apiKey).
func WithAPIKey(key string) Option { return func(c *Client) { c.key = key } }

// WithTimeout bounds a whole call. The default is 2 seconds.
func WithTimeout(d time.Duration) Option { return func(c *Client) { c.client.Timeout = d } }

// WithHTTPClient replaces the HTTP client, for TLS settings, mTLS or a
// transport of your own. Redirects are never followed, also with it.
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		copied := *hc
		c.client = &copied
	}
}

// New returns a client for the runtime at baseURL, for example
// "http://127.0.0.1:8080".
func New(baseURL string, opts ...Option) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("policy manager: %q is not an http or https URL", baseURL)
	}
	c := &Client{base: strings.TrimRight(baseURL, "/"), client: &http.Client{Timeout: 2 * time.Second}}
	for _, opt := range opts {
		opt(c)
	}
	// A redirect is not an answer: the key and the input must not travel
	// to wherever it points.
	c.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c, nil
}

func (r Request) wire() map[string]any {
	m := map[string]any{"policy": r.Policy, "input": r.Input}
	if r.Input == nil {
		m["input"] = map[string]any{}
	}
	if r.Version != 0 {
		m["version"] = r.Version
	}
	return m
}

const maxResponseBytes = 16 << 20

// post sends a body and returns the status and the decoded answer.
func (c *Client) post(ctx context.Context, path string, body any) (int, map[string]any, *Error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, nil, &Error{Code: CodeBadResponse, Message: "the request cannot be written as JSON: " + err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, &Error{Code: CodeTransport, Message: err.Error(), Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, nil, &Error{Code: CodeTransport, Message: "the runtime did not answer: " + reason(err), Err: err}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return 0, nil, &Error{Code: CodeTransport, Message: "the answer could not be read: " + reason(err), Status: resp.StatusCode, Err: err}
	}
	if len(data) > maxResponseBytes {
		return 0, nil, &Error{Code: CodeBadResponse, Message: "the answer is larger than 16 MiB", Status: resp.StatusCode}
	}
	var doc map[string]any
	if json.Unmarshal(data, &doc) != nil {
		doc = nil
	}
	if resp.StatusCode != http.StatusOK {
		if e, ok := doc["error"].(map[string]any); ok {
			if code, _ := e["code"].(string); code != "" {
				message, _ := e["message"].(string)
				return resp.StatusCode, nil, &Error{Code: code, Message: message, Status: resp.StatusCode}
			}
		}
		return resp.StatusCode, nil, &Error{Code: CodeBadResponse, Message: "the answer is not an error of the runtime; is this the address of a Verdict?", Status: resp.StatusCode}
	}
	if doc == nil {
		return resp.StatusCode, nil, &Error{Code: CodeBadResponse, Message: "the answer is not a JSON object", Status: resp.StatusCode}
	}
	return resp.StatusCode, doc, nil
}

func reason(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			return "timeout"
		}
		return ue.Err.Error()
	}
	return err.Error()
}

// decision reads an output document. Anything that is not one is an
// error: a partial answer is never turned into a decision.
func decision(doc map[string]any, status int) (*Decision, *Error) {
	bad := func(what string) (*Decision, *Error) {
		return nil, &Error{Code: CodeBadResponse, Message: "the answer is not a decision: " + what, Status: status}
	}
	d := &Decision{}
	d.Status, _ = doc["status"].(string)
	switch d.Status {
	case Fired:
		if doc["outcome"] == nil {
			return bad("FIRED without an outcome")
		}
	case NotApplicable, Indeterminate, Escalate:
	default:
		return bad("unknown status")
	}
	d.Outcome = doc["outcome"]
	d.Reason, _ = doc["reason"].(string)
	list, ok := doc["obligations"].([]any)
	if !ok {
		return bad("no obligations")
	}
	d.Obligations = make([]map[string]any, 0, len(list))
	for _, o := range list {
		m, ok := o.(map[string]any)
		if !ok {
			return bad("an obligation that is not an object")
		}
		d.Obligations = append(d.Obligations, m)
	}
	trace, ok := doc["trace"].(map[string]any)
	if !ok {
		return bad("no trace")
	}
	d.Trace.Raw = trace
	d.Trace.Policy, _ = trace["policy"].(string)
	d.Trace.Bundle, _ = trace["bundle"].(string)
	d.Trace.Mode, _ = trace["mode"].(string)
	version, ok := trace["version"].(float64)
	if d.Trace.Policy == "" || !ok || d.Trace.Mode == "" {
		return bad("a trace without policy, version or mode")
	}
	d.Trace.Version = int(version)
	return d, nil
}

// Decide asks for one decision. The error, when there is one, is always
// an *Error.
func (c *Client) Decide(ctx context.Context, r Request) (*Decision, error) {
	status, doc, e := c.post(ctx, "/v1/decide", r.wire())
	if e != nil {
		return nil, e
	}
	d, e := decision(doc, status)
	if e != nil {
		return nil, e
	}
	return d, nil
}

// DecideBatch asks for several decisions in one call (the runtime needs
// interfaces.http.endpoints.batch). All are decided against the same
// bundle. The results are in the order of the requests; each is a
// decision or its own error. The returned error is for the call as a
// whole, and then there are no results.
func (c *Client) DecideBatch(ctx context.Context, requests []Request) ([]Result, error) {
	wire := make([]any, len(requests))
	for i, r := range requests {
		wire[i] = r.wire()
	}
	status, doc, e := c.post(ctx, "/v1/decide/batch", map[string]any{"requests": wire})
	if e != nil {
		return nil, e
	}
	list, ok := doc["results"].([]any)
	if !ok || len(list) != len(requests) {
		return nil, &Error{Code: CodeBadResponse, Message: "the answer does not have one result for each request", Status: status}
	}
	results := make([]Result, len(list))
	for i, entry := range list {
		m, _ := entry.(map[string]any)
		switch {
		case m["output"] != nil:
			out, _ := m["output"].(map[string]any)
			if d, e := decision(out, status); e != nil {
				results[i].Err = e
			} else {
				results[i].Decision = d
			}
		case m["error"] != nil:
			body, _ := m["error"].(map[string]any)
			code, _ := body["code"].(string)
			message, _ := body["message"].(string)
			if code == "" {
				code, message = CodeBadResponse, "a result with an error that has no code"
			}
			results[i].Err = &Error{Code: code, Message: message}
		default:
			results[i].Err = &Error{Code: CodeBadResponse, Message: "a result that is neither an output nor an error", Status: status}
		}
	}
	return results, nil
}
