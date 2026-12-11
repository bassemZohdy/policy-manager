package operator

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// The custom resource (deploy/kubernetes/crd.yaml).
const (
	Group    = "policymanager.bassemzohdy.github.io"
	Version  = "v1alpha1"
	Resource = "policies"
)

// Policy is a Policy object of the cluster.
type Policy struct {
	Metadata Metadata `json:"metadata"`
	Spec     Spec     `json:"spec"`
	Status   Status   `json:"status"`
}

// Metadata is what the operator reads of an object's metadata.
type Metadata struct {
	Name              string     `json:"name"`
	Namespace         string     `json:"namespace"`
	UID               string     `json:"uid"`
	ResourceVersion   string     `json:"resourceVersion"`
	Generation        int64      `json:"generation"`
	CreationTimestamp time.Time  `json:"creationTimestamp"`
	DeletionTimestamp *time.Time `json:"deletionTimestamp"`
}

// Spec is what a Policy object asks for.
type Spec struct {
	// Document is the policy document, as Studio takes it.
	Document json.RawMessage `json:"document"`
	// Tests are the test cases saved with the policy. Absent: the test
	// cases Studio has are left alone.
	Tests json.RawMessage `json:"tests"`
}

// Status is what the operator writes back.
type Status struct {
	ObservedGeneration int64       `json:"observedGeneration,omitempty"`
	Phase              string      `json:"phase,omitempty"`
	PolicyID           string      `json:"policyId,omitempty"`
	Version            int         `json:"version,omitempty"`
	Bundle             string      `json:"bundle,omitempty"`
	Review             int64       `json:"review,omitempty"`
	Message            string      `json:"message,omitempty"`
	Conditions         []Condition `json:"conditions,omitempty"`
}

// Condition is a Kubernetes status condition.
type Condition struct {
	Type               string    `json:"type"`
	Status             string    `json:"status"`
	Reason             string    `json:"reason"`
	Message            string    `json:"message"`
	ObservedGeneration int64     `json:"observedGeneration"`
	LastTransitionTime time.Time `json:"lastTransitionTime"`
}

func (p *Policy) key() string { return p.Metadata.Namespace + "/" + p.Metadata.Name }

// kube is as much of a Kubernetes client as the operator needs: list,
// watch and patch the status of one kind of object.
type kube struct {
	base      string
	namespace string // "" for every namespace
	tokenFile string
	client    *http.Client // requests with a deadline
	stream    *http.Client // watches
}

// errGone: the resource version of a watch is too old, list again.
var errGone = errors.New("the resource version is too old")

func newKube(apiServer, namespace, tokenFile, caFile string, timeout time.Duration) (*kube, error) {
	if apiServer == "" {
		host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
		if host == "" || port == "" {
			return nil, errors.New("kubernetes.apiServer is empty and this process is not in a pod (no KUBERNETES_SERVICE_HOST)")
		}
		apiServer = "https://" + net.JoinHostPort(host, port)
	}
	u, err := url.Parse(apiServer)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("kubernetes.apiServer: %q is not an http or https URL", apiServer)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil // the API server is reached directly, with the service account's token
	if caFile != "" && u.Scheme == "https" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("kubernetes.caFile: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("kubernetes.caFile: %s holds no certificate", caFile)
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	if tokenFile != "" {
		if _, err := os.Stat(tokenFile); err != nil {
			return nil, fmt.Errorf("kubernetes.tokenFile: %w", err)
		}
	}
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &kube{
		base: strings.TrimRight(apiServer, "/"), namespace: namespace, tokenFile: tokenFile,
		client: &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: noRedirect},
		stream: &http.Client{Transport: transport, CheckRedirect: noRedirect},
	}, nil
}

func (k *kube) collection() string {
	if k.namespace == "" {
		return "/apis/" + Group + "/" + Version + "/" + Resource
	}
	return "/apis/" + Group + "/" + Version + "/namespaces/" + url.PathEscape(k.namespace) + "/" + Resource
}

func (k *kube) request(ctx context.Context, method, path, contentType string, body []byte) (*http.Request, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, k.base+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if k.tokenFile != "" {
		// Read every time: the cluster rotates the token.
		token, err := os.ReadFile(k.tokenFile)
		if err != nil {
			return nil, fmt.Errorf("the service account token: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	}
	return req, nil
}

// apiError reads an error answer of the API server.
func apiError(resp *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var status struct {
		Message string `json:"message"`
		Reason  string `json:"reason"`
	}
	if json.Unmarshal(raw, &status) == nil && status.Message != "" {
		return fmt.Errorf("the API server answered %d %s: %s", resp.StatusCode, status.Reason, status.Message)
	}
	return fmt.Errorf("the API server answered %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
}

// list returns every Policy object and the resource version to watch from.
func (k *kube) list(ctx context.Context) ([]Policy, string, error) {
	var all []Policy
	next := ""
	for {
		q := url.Values{"limit": {"250"}}
		if next != "" {
			q.Set("continue", next)
		}
		req, err := k.request(ctx, http.MethodGet, k.collection()+"?"+q.Encode(), "", nil)
		if err != nil {
			return nil, "", err
		}
		resp, err := k.client.Do(req)
		if err != nil {
			return nil, "", err
		}
		if resp.StatusCode != http.StatusOK {
			err := apiError(resp)
			resp.Body.Close()
			return nil, "", err
		}
		var page struct {
			Metadata struct {
				ResourceVersion string `json:"resourceVersion"`
				Continue        string `json:"continue"`
			} `json:"metadata"`
			Items []Policy `json:"items"`
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 256<<20)).Decode(&page)
		resp.Body.Close()
		if err != nil {
			return nil, "", fmt.Errorf("the list of the API server: %w", err)
		}
		all = append(all, page.Items...)
		if page.Metadata.Continue == "" {
			return all, page.Metadata.ResourceVersion, nil
		}
		next = page.Metadata.Continue
	}
}

// event is one change the API server reports.
type event struct {
	Type   string // ADDED, MODIFIED, DELETED
	Policy Policy
}

// watch reports changes since resourceVersion until the stream ends, and
// returns the resource version to continue from. errGone means that the
// caller has to list again.
func (k *kube) watch(ctx context.Context, resourceVersion string, emit func(event)) (string, error) {
	q := url.Values{"watch": {"1"}, "resourceVersion": {resourceVersion}, "allowWatchBookmarks": {"true"}, "timeoutSeconds": {"240"}}
	req, err := k.request(ctx, http.MethodGet, k.collection()+"?"+q.Encode(), "", nil)
	if err != nil {
		return resourceVersion, err
	}
	resp, err := k.stream.Do(req)
	if err != nil {
		return resourceVersion, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusGone {
		return resourceVersion, errGone
	}
	if resp.StatusCode != http.StatusOK {
		return resourceVersion, apiError(resp)
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var line struct {
			Type   string          `json:"type"`
			Object json.RawMessage `json:"object"`
		}
		if err := dec.Decode(&line); err != nil {
			if errors.Is(err, io.EOF) || ctx.Err() != nil {
				return resourceVersion, nil
			}
			return resourceVersion, err
		}
		switch line.Type {
		case "ERROR":
			var status struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			}
			json.Unmarshal(line.Object, &status)
			if status.Code == http.StatusGone {
				return resourceVersion, errGone
			}
			return resourceVersion, fmt.Errorf("the watch ended with an error: %d %s", status.Code, status.Message)
		case "BOOKMARK", "ADDED", "MODIFIED", "DELETED":
			var p Policy
			if err := json.Unmarshal(line.Object, &p); err != nil {
				return resourceVersion, fmt.Errorf("an object of the watch: %w", err)
			}
			if p.Metadata.ResourceVersion != "" {
				resourceVersion = p.Metadata.ResourceVersion
			}
			if line.Type != "BOOKMARK" {
				emit(event{Type: line.Type, Policy: p})
			}
		}
	}
}

// patchStatus replaces the status of one object. Fields that are empty
// are removed from the object.
func (k *kube) patchStatus(ctx context.Context, namespace, name string, st Status) error {
	fields := map[string]any{}
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	// In a merge patch a field that is left out stays, and null removes it.
	for _, name := range []string{"observedGeneration", "phase", "policyId", "version", "bundle", "review", "message", "conditions"} {
		if _, set := fields[name]; !set {
			fields[name] = nil
		}
	}
	body, err := json.Marshal(map[string]any{"status": fields})
	if err != nil {
		return err
	}
	path := "/apis/" + Group + "/" + Version + "/namespaces/" + url.PathEscape(namespace) + "/" + Resource + "/" + url.PathEscape(name) + "/status"
	req, err := k.request(ctx, http.MethodPatch, path, "application/merge-patch+json", body)
	if err != nil {
		return err
	}
	resp, err := k.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil // the object was deleted in the meantime
	}
	if resp.StatusCode/100 != 2 {
		return apiError(resp)
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<20))
	return nil
}
