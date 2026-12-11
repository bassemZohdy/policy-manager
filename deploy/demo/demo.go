// Package demo loads the demo policies into Studio and sends the demo
// requests to Verdict. It uses only the public APIs of the two components,
// so it is also a small example of a client.
package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/bassemZohdy/policy-manager/spec"
)

// Client holds what both steps need.
type Client struct {
	HTTP *http.Client
	Out  io.Writer
	// Wait is how long to keep retrying while a component starts.
	Wait time.Duration
}

func (c *Client) call(ctx context.Context, method, url, bearer string, body any) (int, map[string]any, error) {
	var rd io.Reader
	if body != nil {
		j, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(j)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	var m map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &m); err != nil {
			return resp.StatusCode, nil, fmt.Errorf("%s %s: status %d with a body that is not a JSON object", method, url, resp.StatusCode)
		}
	}
	return resp.StatusCode, m, nil
}

// retry runs f until it succeeds or the wait runs out. f returns done=false
// to ask for another attempt.
func (c *Client) retry(ctx context.Context, what string, f func() (done bool, err error)) error {
	deadline := time.Now().Add(c.Wait)
	for {
		done, err := f()
		if done {
			return err
		}
		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("gave up waiting for %s: %w", what, err)
			}
			return fmt.Errorf("gave up waiting for %s", what)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func problem(status int, body map[string]any) error {
	if e, ok := body["error"].(map[string]any); ok {
		return fmt.Errorf("status %d: %v: %v", status, e["code"], e["message"])
	}
	return fmt.Errorf("status %d", status)
}

// Seed creates and publishes every policy file in dir that Studio does not
// have yet. A policy that already exists is left alone, so running the step
// again never overwrites an edit made in the UI. It returns the number of
// policies it published.
func (c *Client) Seed(ctx context.Context, studioURL, token, dir string) (int, error) {
	studioURL = strings.TrimRight(studioURL, "/")
	names, err := policyFiles(dir)
	if err != nil {
		return 0, err
	}
	if len(names) == 0 {
		return 0, fmt.Errorf("no policy files (.yaml, .yml, .json) in %s", dir)
	}
	// Wait for Studio to answer with our token before doing anything.
	err = c.retry(ctx, "Studio at "+studioURL, func() (bool, error) {
		s, m, err := c.call(ctx, http.MethodGet, studioURL+"/v1/policies", token, nil)
		switch {
		case err != nil:
			return false, err
		case s == http.StatusOK:
			return true, nil
		case s == http.StatusUnauthorized || s == http.StatusForbidden:
			return true, fmt.Errorf("Studio refused the token: %w", problem(s, m))
		}
		return false, problem(s, m)
	})
	if err != nil {
		return 0, err
	}
	published := 0
	for _, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil {
			return published, err
		}
		v, err := spec.Decode(name, raw)
		if err != nil {
			return published, err
		}
		doc, ok := v.(map[string]any)
		id, _ := doc["id"].(string)
		if !ok || id == "" {
			return published, fmt.Errorf("%s: not a policy document with an id", name)
		}
		s, m, err := c.call(ctx, http.MethodGet, studioURL+"/v1/policies/"+id, token, nil)
		if err != nil {
			return published, err
		}
		if s == http.StatusOK {
			fmt.Fprintf(c.Out, "kept       %s (already in Studio)\n", id)
			continue
		}
		if s != http.StatusNotFound {
			return published, fmt.Errorf("look up %s: %w", id, problem(s, m))
		}
		if s, m, err = c.call(ctx, http.MethodPost, studioURL+"/v1/policies", token, map[string]any{"document": doc}); err != nil {
			return published, err
		} else if s != http.StatusCreated {
			return published, fmt.Errorf("create %s: %w", id, problem(s, m))
		}
		if s, m, err = c.call(ctx, http.MethodPost, studioURL+"/v1/policies/"+id+"/publish", token, nil); err != nil {
			return published, err
		} else if s != http.StatusCreated {
			return published, fmt.Errorf("publish %s: %w", id, problem(s, m))
		}
		published++
		fmt.Fprintf(c.Out, "published  %s\n", id)
	}
	return published, nil
}

func policyFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		switch filepath.Ext(e.Name()) {
		case ".yaml", ".yml", ".json":
			if !e.IsDir() {
				names = append(names, filepath.Join(dir, e.Name()))
			}
		}
	}
	sort.Strings(names)
	return names, nil
}

// Request is one entry of the demo requests file.
type Request struct {
	Name   string         `json:"name"`
	Policy string         `json:"policy"`
	Input  any            `json:"input"`
	Expect map[string]any `json:"expect"`
}

// LoadRequests reads a requests file (YAML or JSON).
func LoadRequests(name string) ([]Request, error) {
	raw, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	v, err := spec.Decode(name, raw)
	if err != nil {
		return nil, err
	}
	j, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var reqs []Request
	dec := json.NewDecoder(bytes.NewReader(j))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&reqs); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if len(reqs) == 0 {
		return nil, fmt.Errorf("%s: no requests", name)
	}
	return reqs, nil
}

// Try sends every request to Verdict and prints the decision next to what
// was expected. It returns the number of requests whose decision differed.
// It first waits until Verdict serves every policy the requests name.
func (c *Client) Try(ctx context.Context, verdictURL, apiKey string, reqs []Request) (int, error) {
	decideURL := strings.TrimRight(verdictURL, "/") + "/v1/decide"
	decide := func(r Request) (int, map[string]any, error) {
		return c.call(ctx, http.MethodPost, decideURL, apiKey, map[string]any{"policy": r.Policy, "input": r.Input})
	}
	seen := map[string]bool{}
	for _, r := range reqs {
		if seen[r.Policy] {
			continue
		}
		seen[r.Policy] = true
		r := r
		err := c.retry(ctx, "Verdict to serve policy "+r.Policy, func() (bool, error) {
			s, m, err := decide(r)
			switch {
			case err != nil:
				return false, err
			case s == http.StatusOK:
				return true, nil
			case s == http.StatusUnauthorized || s == http.StatusForbidden:
				return true, fmt.Errorf("Verdict refused the API key: %w", problem(s, m))
			}
			// No bundle yet, or the policy has not arrived: wait for the next sync.
			return false, problem(s, m)
		})
		if err != nil {
			return 0, err
		}
	}
	failed := 0
	for _, r := range reqs {
		s, out, err := decide(r)
		if err != nil {
			return failed, err
		}
		in, _ := json.Marshal(r.Input)
		fmt.Fprintf(c.Out, "\n%s\n  policy   %s\n  input    %s\n", r.Name, r.Policy, in)
		if s != http.StatusOK {
			failed++
			fmt.Fprintf(c.Out, "  FAILED   %v\n", problem(s, out))
			continue
		}
		outcome, _ := json.Marshal(out["outcome"])
		fmt.Fprintf(c.Out, "  decision %s (%v)", outcome, out["status"])
		if reason, _ := out["reason"].(string); reason != "" {
			fmt.Fprintf(c.Out, ": %s", reason)
		}
		fmt.Fprintln(c.Out)
		var wrong []string
		for k, want := range r.Expect {
			if !same(out[k], want) {
				w, _ := json.Marshal(want)
				g, _ := json.Marshal(out[k])
				wrong = append(wrong, fmt.Sprintf("%s is %s, expected %s", k, g, w))
			}
		}
		if len(wrong) > 0 {
			failed++
			sort.Strings(wrong)
			fmt.Fprintf(c.Out, "  FAILED   %s\n", strings.Join(wrong, "; "))
		}
	}
	fmt.Fprintf(c.Out, "\n%d of %d demo requests answered as expected\n", len(reqs)-failed, len(reqs))
	return failed, nil
}

// same compares two JSON values, treating numbers by value (20 equals 20.0).
func same(a, b any) bool {
	na, aok := number(a)
	nb, bok := number(b)
	if aok || bok {
		return aok && bok && na == nb
	}
	return reflect.DeepEqual(a, b)
}

func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	}
	return 0, false
}
