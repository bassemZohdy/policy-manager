package operator_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/operator"
	studio "github.com/bassemZohdy/policy-manager/studio-api"
)

// cluster is a real kube-apiserver with a real etcd behind it, and
// nothing else: no scheduler, no controllers, no nodes. It is enough to
// have Kubernetes itself judge the manifests and to run the operator
// against the real list, watch, status and RBAC.
type cluster struct {
	t      *testing.T
	url    string
	ca     string // file
	client *http.Client
}

const (
	adminToken    = "admin-token-0123456789abcdef"
	operatorToken = "operator-token-0123456789abcdef"
)

func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return fmt.Sprint(l.Addr().(*net.TCPAddr).Port)
}

func startCluster(t *testing.T, apiserver, etcd string) *cluster {
	t.Helper()
	dir := t.TempDir()
	run := func(name string, bin string, args ...string) {
		logFile, err := os.Create(filepath.Join(dir, name+".log"))
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bin, args...)
		cmd.Stdout, cmd.Stderr = logFile, logFile
		if err := cmd.Start(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Cleanup(func() {
			cmd.Process.Kill()
			cmd.Wait()
			logFile.Close()
			if t.Failed() {
				if raw, err := os.ReadFile(logFile.Name()); err == nil {
					t.Logf("the end of the log of %s:\n%s", name, raw[max(0, len(raw)-3000):])
				}
			}
		})
	}
	etcdURL := "http://127.0.0.1:" + freePort(t)
	run("etcd", etcd, "--data-dir", filepath.Join(dir, "etcd"), "--listen-client-urls", etcdURL, "--advertise-client-urls", etcdURL,
		"--listen-peer-urls", "http://127.0.0.1:"+freePort(t), "--unsafe-no-fsync")

	// The keys service account tokens would be signed with; the API server
	// does not start without them.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	private := filepath.Join(dir, "sa.key")
	public := filepath.Join(dir, "sa.pub")
	pub, _ := x509.MarshalPKIXPublicKey(&key.PublicKey)
	os.WriteFile(private, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600)
	os.WriteFile(public, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pub}), 0o600)
	// Two callers: an administrator, and the operator as its service account.
	tokens := filepath.Join(dir, "tokens.csv")
	os.WriteFile(tokens, []byte(adminToken+",admin,1,system:masters\n"+operatorToken+",system:serviceaccount:policies:policy-operator,2\n"), 0o600)

	port := freePort(t)
	certs := filepath.Join(dir, "certs")
	run("kube-apiserver", apiserver, "--etcd-servers", etcdURL, "--cert-dir", certs, "--secure-port", port, "--bind-address", "127.0.0.1",
		"--service-account-issuer", "https://kubernetes.default.svc", "--service-account-key-file", public, "--service-account-signing-key-file", private,
		"--service-cluster-ip-range", "10.0.0.0/24", "--authorization-mode", "RBAC", "--token-auth-file", tokens, "--disable-admission-plugins", "ServiceAccount")

	c := &cluster{t: t, url: "https://127.0.0.1:" + port, ca: filepath.Join(certs, "apiserver.crt")}
	deadline := time.Now().Add(90 * time.Second)
	for {
		if pemBytes, err := os.ReadFile(c.ca); err == nil && c.client == nil {
			pool := x509.NewCertPool()
			if pool.AppendCertsFromPEM(pemBytes) {
				c.client = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}}
			}
		}
		if c.client != nil {
			if status, _ := c.do("GET", "/readyz", adminToken, "", nil); status == 200 {
				return c
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the API server did not become ready")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (c *cluster) do(method, path, token, contentType string, body any) (int, map[string]any) {
	var rd io.Reader
	if raw, ok := body.([]byte); ok {
		rd = bytes.NewReader(raw)
	} else if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
		if contentType == "" {
			contentType = "application/json"
		}
	}
	req, _ := http.NewRequest(method, c.url+path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, map[string]any{"error": err.Error()}
	}
	defer resp.Body.Close()
	var m map[string]any
	json.NewDecoder(resp.Body).Decode(&m)
	return resp.StatusCode, m
}

// collections says where each kind of the manifests is created.
var collections = map[string]string{
	"CustomResourceDefinition": "/apis/apiextensions.k8s.io/v1/customresourcedefinitions",
	"Namespace":                "/api/v1/namespaces",
	"ServiceAccount":           "/api/v1/namespaces/%s/serviceaccounts",
	"Role":                     "/apis/rbac.authorization.k8s.io/v1/namespaces/%s/roles",
	"RoleBinding":              "/apis/rbac.authorization.k8s.io/v1/namespaces/%s/rolebindings",
	"Deployment":               "/apis/apps/v1/namespaces/%s/deployments",
	"Policy":                   "/apis/" + operator.Group + "/" + operator.Version + "/namespaces/%s/policies",
}

// create is kubectl create with strict validation: a field Kubernetes
// does not know is an error, not something to drop.
func (c *cluster) create(object map[string]any) (int, map[string]any) {
	c.t.Helper()
	kind, _ := object["kind"].(string)
	path, ok := collections[kind]
	if !ok {
		c.t.Fatalf("the test does not know where a %s goes", kind)
	}
	if strings.Contains(path, "%s") {
		path = fmt.Sprintf(path, object["metadata"].(map[string]any)["namespace"])
	}
	return c.do("POST", path+"?fieldValidation=Strict", adminToken, "", object)
}

func (c *cluster) mustCreate(object map[string]any) {
	c.t.Helper()
	if status, m := c.create(object); status != 201 {
		c.t.Fatalf("Kubernetes refused the %v %v: %d %v", object["kind"], object["metadata"], status, m["message"])
	}
}

func (c *cluster) policy(namespace, name string) (operator.Policy, map[string]any) {
	c.t.Helper()
	status, m := c.do("GET", fmt.Sprintf(collections["Policy"], namespace)+"/"+name, adminToken, "", nil)
	if status != 200 {
		c.t.Fatalf("get %s/%s: %d %v", namespace, name, status, m)
	}
	var p operator.Policy
	raw, _ := json.Marshal(m)
	json.Unmarshal(raw, &p)
	return p, m
}

func (c *cluster) eventually(what, namespace, name string, ok func(operator.Policy) bool) operator.Policy {
	c.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var p operator.Policy
	for time.Now().Before(deadline) {
		if p, _ = c.policy(namespace, name); ok(p) {
			return p
		}
		time.Sleep(50 * time.Millisecond)
	}
	c.t.Fatalf("timed out waiting for %s; the status of %s/%s is %+v", what, namespace, name, p.Status)
	return p
}

// The operator and the manifests against Kubernetes itself. It runs where
// the two binaries are named:
//
//	PM_TEST_KUBE_APISERVER=/path/to/kube-apiserver PM_TEST_ETCD=/path/to/etcd go test ./operator/ -run TestAgainstKubernetes
func TestAgainstKubernetes(t *testing.T) {
	apiserver, etcd := os.Getenv("PM_TEST_KUBE_APISERVER"), os.Getenv("PM_TEST_ETCD")
	if apiserver == "" || etcd == "" {
		t.Skip("PM_TEST_KUBE_APISERVER and PM_TEST_ETCD are not set: the operator is NOT tested against a real API server")
	}
	c := startCluster(t, apiserver, etcd)

	// Kubernetes accepts the CRD and serves the new kind.
	c.mustCreate(decode(t, "../deploy/kubernetes/crd.yaml")[0])
	crdPath := collections["CustomResourceDefinition"] + "/" + operator.Resource + "." + operator.Group
	deadline := time.Now().Add(30 * time.Second)
	for established := false; !established; {
		_, m := c.do("GET", crdPath, adminToken, "", nil)
		status, _ := m["status"].(map[string]any)
		for _, cond := range asList(status["conditions"]) {
			cd := cond.(map[string]any)
			if cd["type"] == "NonStructuralSchema" && cd["status"] == "True" {
				t.Fatalf("Kubernetes calls the schema of the CRD non-structural: %v", cd["message"])
			}
			established = established || (cd["type"] == "Established" && cd["status"] == "True")
		}
		if time.Now().After(deadline) {
			t.Fatalf("the CRD was not established: %v", status)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// ... and the rest of the manifests: account, role, binding, deployment.
	c.mustCreate(map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": "policies"}})
	c.mustCreate(map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": "elsewhere"}})
	for _, object := range decode(t, "../deploy/kubernetes/operator.yaml") {
		c.mustCreate(object)
	}

	// What the schema must refuse, Kubernetes refuses.
	for name, specYAML := range map[string]string{
		"no document":      "tests: []\n",
		"no id":            "document: { scope: { kind: deployment } }\n",
		"an id of no use":  "document: { id: Not_An_Id }\n",
		"tests not a list": "document: { id: a }\ntests: { name: x }\n",
	} {
		object := policyObject(t, "policies", "bad", specYAML)
		// 422 from the schema, or 400 where strict decoding notices first.
		if status, m := c.create(object); status != 422 && status != 400 {
			t.Errorf("%s: Kubernetes answered %d %v", name, status, m["message"])
		}
	}

	// The operator, as its service account, with the role of the manifest.
	cfg, err := config.Load(config.Studio, config.Source{Env: []string{"PM_STUDIO_REGISTRY_STORE=memory", "PM_STUDIO_AUTH_TOKEN=" + studioToken, "PM_STUDIO_INTERFACES_LISTEN=127.0.0.1:0"}})
	if err != nil {
		t.Fatal(err)
	}
	st, err := studio.New(context.Background(), cfg, studio.Options{Log: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Start(); err != nil {
		t.Fatal(err)
	}
	defer st.Shutdown(context.Background())
	tokenFile := filepath.Join(t.TempDir(), "token")
	os.WriteFile(tokenFile, []byte(operatorToken), 0o600)
	var logs bytes.Buffer
	ocfg, err := config.Load(config.Operator, config.Source{Env: []string{
		"PM_OPERATOR_STUDIO_URL=http://" + st.Addr(), "PM_OPERATOR_STUDIO_TOKEN=" + studioToken,
		"PM_OPERATOR_KUBERNETES_API_SERVER=" + c.url, "PM_OPERATOR_KUBERNETES_TOKEN_FILE=" + tokenFile, "PM_OPERATOR_KUBERNETES_CA_FILE=" + c.ca,
		"PM_OPERATOR_KUBERNETES_NAMESPACE=policies", "PM_OPERATOR_RESYNC=1s", "PM_OPERATOR_INTERFACES_LISTEN=127.0.0.1:0",
	}})
	if err != nil {
		t.Fatal(err)
	}
	op, err := operator.New(ocfg, operator.Options{Log: &syncWriter{w: &logs}, RetryBase: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := op.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		op.Shutdown(ctx)
		if t.Failed() {
			t.Logf("the log of the operator:\n%s", logs.String())
		}
	}()

	// The example object is created and published; Kubernetes stores the status.
	example := decode(t, "../deploy/kubernetes/example-policy.yaml")[0]
	c.mustCreate(example)
	p := c.eventually("the example to be published", "policies", "maintenance-window", func(p operator.Policy) bool { return p.Status.Phase == operator.PhasePublished })
	if p.Status.Version != 1 || p.Status.PolicyID != "maintenance-window" || p.Status.ObservedGeneration != 1 || p.Metadata.Generation != 1 || ready(p.Status) != "True" {
		t.Errorf("the object after the publish: generation %d, status %+v", p.Metadata.Generation, p.Status)
	}
	// kubectl get shows the columns of the CRD.
	req, _ := http.NewRequest("GET", c.url+fmt.Sprintf(collections["Policy"], "policies"), nil)
	req.Header.Set("Authorization", "Bearer "+adminToken)
	req.Header.Set("Accept", "application/json;as=Table;g=meta.k8s.io;v=v1")
	resp, err := c.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Rows []struct{ Cells []any }
	}
	json.NewDecoder(resp.Body).Decode(&table)
	resp.Body.Close()
	if len(table.Rows) != 1 || fmt.Sprint(table.Rows[0].Cells[:4]) != "[maintenance-window maintenance-window Published 1]" {
		t.Errorf("the table kubectl would print: %+v", table.Rows)
	}

	// A change of the spec is a new generation and a new version; the
	// operator's status patches are not.
	path := fmt.Sprintf(collections["Policy"], "policies") + "/maintenance-window"
	patch := []byte(`{"spec":{"document":{"body":{"when":"input.hourUtc >= 21 || input.hourUtc < 5"}}}}`)
	if status, m := c.do("PATCH", path+"?fieldValidation=Strict", adminToken, "application/merge-patch+json", patch); status != 200 {
		t.Fatalf("patching the spec: %d %v", status, m["message"])
	}
	p = c.eventually("the second version", "policies", "maintenance-window", func(p operator.Policy) bool {
		return p.Status.Phase == operator.PhasePublished && p.Status.Version == 2
	})
	if p.Metadata.Generation != 2 || p.Status.ObservedGeneration != 2 {
		t.Errorf("generation %d, observed %d", p.Metadata.Generation, p.Status.ObservedGeneration)
	}
	time.Sleep(2500 * time.Millisecond) // two passes
	again, _ := c.policy("policies", "maintenance-window")
	if again.Metadata.ResourceVersion != p.Metadata.ResourceVersion {
		t.Errorf("the operator wrote to an object that did not change: resource version %s, then %s", p.Metadata.ResourceVersion, again.Metadata.ResourceVersion)
	}

	// What Studio refuses is in the status, and Kubernetes takes that status.
	bad := []byte(`{"spec":{"document":{"body":{"when":"input.hourUtc >="}}}}`)
	if status, m := c.do("PATCH", path, adminToken, "application/merge-patch+json", bad); status != 200 {
		t.Fatalf("patching the spec: %d %v", status, m["message"])
	}
	p = c.eventually("the refusal", "policies", "maintenance-window", func(p operator.Policy) bool { return p.Status.Phase == operator.PhaseRefused })
	if !strings.Contains(p.Status.Message, "INVALID_POLICY") || p.Status.ObservedGeneration != 3 || p.Status.Version != 0 || p.Status.Bundle != "" {
		t.Errorf("the status of a refused object: %+v", p.Status)
	}

	// The role of the manifest is all the operator has.
	elsewhere := fmt.Sprintf(collections["Policy"], "elsewhere")
	if status, _ := c.do("GET", elsewhere, operatorToken, "", nil); status != 403 {
		t.Errorf("the operator may list another namespace: %d", status)
	}
	if status, _ := c.do("GET", "/apis/"+operator.Group+"/"+operator.Version+"/policies", operatorToken, "", nil); status != 403 {
		t.Errorf("the operator may list every namespace: %d", status)
	}
	if status, _ := c.do("PATCH", path, operatorToken, "application/merge-patch+json", patch); status != 403 {
		t.Errorf("the operator may change the spec of an object: %d", status)
	}
	if status, _ := c.do("DELETE", path, operatorToken, "", nil); status != 403 {
		t.Errorf("the operator may delete an object: %d", status)
	}
	if status, _ := c.do("GET", "/api/v1/namespaces/policies/secrets", operatorToken, "", nil); status != 403 {
		t.Errorf("the operator may read secrets: %d", status)
	}

	// An object elsewhere is not touched.
	c.mustCreate(policyObject(t, "elsewhere", "window", window("not-watched", 22)))
	time.Sleep(1500 * time.Millisecond)
	if p, _ := c.policy("elsewhere", "window"); p.Status.Phase != "" {
		t.Errorf("an object outside the watched namespace was touched: %+v", p.Status)
	}

	// A deleted object is gone from the cluster; the policy stays in Studio.
	if status, m := c.do("DELETE", path, adminToken, "", nil); status != 200 {
		t.Fatalf("delete: %d %v", status, m["message"])
	}
	time.Sleep(300 * time.Millisecond)
	req, _ = http.NewRequest("GET", "http://"+st.Addr()+"/v1/policies/maintenance-window", nil)
	req.Header.Set("Authorization", "Bearer "+studioToken)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var sum map[string]any
	json.NewDecoder(resp.Body).Decode(&sum)
	resp.Body.Close()
	if sum["latestVersion"] != float64(2) {
		t.Errorf("the policy in Studio after the object was deleted: %v", sum)
	}
}

func policyObject(t *testing.T, namespace, name, specYAML string) map[string]any {
	t.Helper()
	file := filepath.Join(t.TempDir(), "spec.yaml")
	if err := os.WriteFile(file, []byte(specYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"apiVersion": operator.Group + "/" + operator.Version, "kind": "Policy",
		"metadata": map[string]any{"name": name, "namespace": namespace}, "spec": decode(t, file)[0],
	}
}
