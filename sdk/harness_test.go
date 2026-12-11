package sdk

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/bassemZohdy/policy-manager/config"
	"github.com/bassemZohdy/policy-manager/core/bundle"
	"github.com/bassemZohdy/policy-manager/core/conformance"
	"github.com/bassemZohdy/policy-manager/verdict"
)

const apiKey = "sdk-harness-key-0123456789ab"

// An SDK under test: where its driver is and how to start it.
type sdkUnderTest struct {
	name    string
	dir     string   // working directory of the driver
	command []string // the driver
	needs   string   // the program that must be installed
}

var sdks = []sdkUnderTest{
	{name: "go", dir: "go", command: []string{"go", "run", "./cmd/conformance-driver"}, needs: "go"},
	{name: "python", dir: "python", command: []string{"python3", "conformance_driver.py"}, needs: "python3"},
	{name: "typescript", dir: "typescript", command: []string{"node", "conformance-driver.mjs"}, needs: "node"},
	{name: "java", dir: "java", command: []string{"bash", "driver.sh"}, needs: "javac"},
}

// required says which SDKs must run. Without PM_SDK_REQUIRE an SDK whose
// toolchain is not installed is skipped, and the test says so; CI sets
// the variable, so that nothing is skipped there unnoticed.
func required(name string) bool {
	list := os.Getenv("PM_SDK_REQUIRE")
	if list == "all" {
		return true
	}
	for _, n := range strings.Split(list, ",") {
		if strings.TrimSpace(n) == name {
			return true
		}
	}
	return false
}

// driver is a running conformance driver: one JSON document per line in
// each direction.
type driver struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Scanner
}

func startDriver(t *testing.T, s sdkUnderTest, baseURL string) *driver {
	t.Helper()
	cmd := exec.Command(s.command[0], s.command[1:]...)
	cmd.Dir = s.dir
	cmd.Env = append(os.Environ(), "PM_SDK_BASE_URL="+baseURL, "PM_SDK_API_KEY="+apiKey)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting the driver of the %s SDK: %v", s.name, err)
	}
	d := &driver{cmd: cmd, in: in, out: bufio.NewScanner(out)}
	d.out.Buffer(make([]byte, 0, 64<<10), 8<<20)
	t.Cleanup(func() {
		in.Close()
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
		}
	})
	hello, err := d.read(2 * time.Minute) // a first build may take a while
	if err != nil || hello["ready"] != true {
		t.Fatalf("the driver of the %s SDK did not say it is ready: %v %v", s.name, hello, err)
	}
	return d
}

func (d *driver) read(timeout time.Duration) (map[string]any, error) {
	type line struct {
		text string
		ok   bool
	}
	got := make(chan line, 1)
	go func() { ok := d.out.Scan(); got <- line{d.out.Text(), ok} }()
	select {
	case l := <-got:
		if !l.ok {
			return nil, fmt.Errorf("the driver ended: %v", d.out.Err())
		}
		var m map[string]any
		dec := json.NewDecoder(strings.NewReader(l.text))
		dec.UseNumber()
		if err := dec.Decode(&m); err != nil {
			return nil, fmt.Errorf("the driver wrote something that is not JSON: %q", l.text)
		}
		return normalize(m).(map[string]any), nil
	case <-time.After(timeout):
		return nil, fmt.Errorf("the driver did not answer within %s", timeout)
	}
}

// normalize turns json.Number into what encoding/json gives by default,
// after the line was read without losing digits.
func normalize(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = normalize(e)
		}
	case []any:
		for i, e := range x {
			x[i] = normalize(e)
		}
	case json.Number:
		f, _ := x.Float64()
		return f
	}
	return v
}

func (d *driver) ask(message map[string]any) (map[string]any, error) {
	line, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	if _, err := d.in.Write(append(line, '\n')); err != nil {
		return nil, fmt.Errorf("the driver does not read: %v", err)
	}
	return d.read(30 * time.Second)
}

// target runs the vectors through an SDK: the harness loads each suite's
// bundle into Verdict, and the driver sends the requests with the SDK.
type target struct {
	rt    *verdict.Runtime
	src   *verdict.MemorySource
	d     *driver
	batch bool // send every request as a batch of one
}

func (t *target) Load(policies []map[string]any, noBundle bool) error {
	if noBundle {
		t.src.Set(nil)
		t.rt.Service().Swap(nil)
		return nil
	}
	raw, _, err := bundle.Build("conformance", policies)
	if err != nil {
		return err
	}
	t.src.Set(raw)
	if result, err := t.rt.SyncOnce(context.Background()); err != nil || (result != "updated" && result != "unchanged") {
		return fmt.Errorf("sync: %s %v", result, err)
	}
	return nil
}

func (t *target) Decide(request any) (map[string]any, string, error) {
	op := "decide"
	if t.batch {
		op = "batch"
	}
	answer, err := t.d.ask(map[string]any{"op": op, "request": request})
	if err != nil {
		return nil, "", err
	}
	switch {
	case answer["notExpressible"] == true:
		return nil, "", conformance.ErrNotExpressible
	case answer["error"] != nil:
		e, _ := answer["error"].(map[string]any)
		code, _ := e["code"].(string)
		if code == "" {
			return nil, "", fmt.Errorf("the driver reported an error without a code: %v", answer)
		}
		return nil, code, nil
	case answer["output"] != nil:
		out, ok := answer["output"].(map[string]any)
		if !ok {
			return nil, "", fmt.Errorf("the driver's output is not an object: %v", answer)
		}
		return out, "", nil
	}
	return nil, "", fmt.Errorf("the driver's answer has no output, error or notExpressible: %v", answer)
}

func startVerdict(t *testing.T) (*verdict.Runtime, *verdict.MemorySource) {
	t.Helper()
	cfg, err := config.Load(config.Verdict, config.Source{Env: []string{
		"PM_VERDICT_SYNC_URL=http://unused.invalid/v1/bundles/latest", "PM_VERDICT_SYNC_INTERVAL=1h",
		"PM_VERDICT_INTERFACES_HTTP_LISTEN=127.0.0.1:0", "PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN=127.0.0.1:0",
		"PM_VERDICT_INTERFACES_HTTP_AUTH_MODE=apiKey", "PM_VERDICT_INTERFACES_HTTP_AUTH_API_KEY=" + apiKey,
		"PM_VERDICT_INTERFACES_HTTP_ENDPOINTS_BATCH=true", "PM_VERDICT_DECISION_LOG_SINK=discard",
	}})
	if err != nil {
		t.Fatal(err)
	}
	src := &verdict.MemorySource{}
	rt, err := verdict.New(cfg, verdict.Options{Source: src, Log: io.Discard, Evaluators: conformance.Evaluators()})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		rt.Shutdown(ctx)
	})
	return rt, src
}

// A typed SDK cannot send some of the malformed requests of the vectors
// (a policy id that is a number, an unknown member). Those are counted;
// more than this many means the driver is leaving out what it could send.
const maxNotExpressible = 10

// FR-6.6: every SDK passes the policy conformance vectors against a
// running Verdict, through its single decide call and through its batch
// call. What an SDK returns is compared with the whole expected output,
// and what it raises with the expected error code.
func TestSDKConformance(t *testing.T) {
	for _, s := range sdks {
		t.Run(s.name, func(t *testing.T) {
			if _, err := exec.LookPath(s.needs); err != nil {
				if required(s.name) {
					t.Fatalf("the %s SDK must be tested (PM_SDK_REQUIRE) and %s is not installed", s.name, s.needs)
				}
				t.Skipf("%s is not installed: the %s SDK is NOT tested", s.needs, s.name)
			}
			rt, src := startVerdict(t)
			d := startDriver(t, s, "http://"+rt.Addr(verdict.InterfaceHTTP))
			for _, batch := range []bool{false, true} {
				name := "decide"
				if batch {
					name = "batch"
				}
				t.Run(name, func(t *testing.T) {
					rep := conformance.RunPolicyVectors(&target{rt: rt, src: src, d: d, batch: batch}, "cel@1")
					if err := rep.Error(); err != nil {
						t.Fatal(err)
					}
					if rep.Skipped > maxNotExpressible {
						t.Errorf("the driver called %d requests not expressible, at most %d can be", rep.Skipped, maxNotExpressible)
					}
					t.Logf("%d vectors through the %s SDK (%s), %d malformed requests the SDK cannot send", rep.Cases, s.name, name, rep.Skipped)
				})
			}
			// The driver uses the key it was given: a wrong one is an error
			// of the error model, never a decision.
			answer, err := d.ask(map[string]any{"op": "decide", "apiKey": "wrong-key-0123456789abcdef", "request": map[string]any{"policy": "x", "input": map[string]any{}}})
			if e, _ := answer["error"].(map[string]any); err != nil || e["code"] != "UNAUTHENTICATED" {
				t.Errorf("a wrong key: %v %v", answer, err)
			}
			// Nobody listens there: an error that is not a decision.
			answer, err = d.ask(map[string]any{"op": "decide", "baseUrl": "http://127.0.0.1:1", "request": map[string]any{"policy": "x", "input": map[string]any{}}})
			if e, _ := answer["error"].(map[string]any); err != nil || e["code"] != "TRANSPORT" {
				t.Errorf("an unreachable runtime: %v %v", answer, err)
			}
		})
	}
}
