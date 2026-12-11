package verdict

import (
	"encoding/json"
	"io"
	"sync"
	"time"

	"github.com/bassemZohdy/policy-manager/core"
)

// Record is one decision-log record (FR-5.1, FR-8.9).
type Record struct {
	Time      string         `json:"time"`
	Interface string         `json:"interface"`
	Caller    string         `json:"caller"`
	Policy    string         `json:"policy"`
	Version   int            `json:"version"`
	Bundle    string         `json:"bundle"`
	Input     map[string]any `json:"input,omitempty"`
	Output    core.Output    `json:"output"`
	LatencyUs int64          `json:"latencyMicros"`

	redact *core.Redaction // applied by the writer before the sink sees the record
}

// DecisionSink is the port decision records leave through. The built-in
// adapters write JSON lines or discard.
type DecisionSink interface {
	Write(Record)
}

// decisionLog is a bounded, asynchronous writer: a decision never waits
// for the log. When the buffer is full the record is dropped and counted.
type decisionLog struct {
	sink         DecisionSink
	ch           chan Record
	done         chan struct{}
	includeInput bool
	dropped      func()
	once         sync.Once
}

func newDecisionLog(sink DecisionSink, includeInput bool, dropped func()) *decisionLog {
	l := &decisionLog{sink: sink, ch: make(chan Record, 4096), done: make(chan struct{}), includeInput: includeInput, dropped: dropped}
	go func() {
		defer close(l.done)
		for r := range l.ch {
			// Redaction (FR-5.3) happens here, off the decision path, and
			// before the only call that hands a record to a sink.
			r.Input, r.Output = r.redact.Apply(r.Input, r.Output)
			r.redact = nil
			l.sink.Write(r)
		}
	}()
	return l
}

func (l *decisionLog) log(iface, caller string, input map[string]any, out core.Output, redact *core.Redaction, took time.Duration, now time.Time) {
	r := Record{
		Time: now.UTC().Format(time.RFC3339Nano), Interface: iface, Caller: caller,
		Policy: out.Trace.Policy, Version: out.Trace.Version, Bundle: out.Trace.Bundle,
		Output: out, LatencyUs: took.Microseconds(), redact: redact,
	}
	if l.includeInput {
		r.Input = input
	}
	select {
	case l.ch <- r:
	default:
		l.dropped()
	}
}

// close flushes what is buffered and stops the writer.
func (l *decisionLog) close() {
	l.once.Do(func() { close(l.ch) })
	<-l.done
}

// JSONLines writes each record as one JSON line.
type JSONLines struct {
	mu sync.Mutex
	W  io.Writer
}

func (j *JSONLines) Write(r Record) {
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	j.mu.Lock()
	j.W.Write(append(b, '\n'))
	j.mu.Unlock()
}

// Discard drops every record.
type Discard struct{}

func (Discard) Write(Record) {}

// MemorySink keeps records in memory; it is the in-memory adapter of the
// port, for tests.
type MemorySink struct {
	mu      sync.Mutex
	records []Record
}

func (m *MemorySink) Write(r Record) {
	m.mu.Lock()
	m.records = append(m.records, r)
	m.mu.Unlock()
}

// Records returns a copy of what was written.
func (m *MemorySink) Records() []Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Record(nil), m.records...)
}
