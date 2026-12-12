package verdict

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Shipping decision records to a store (FR-5.4, ADR-026). The shipper is
// a decision sink behind the decision log's writer: records reach it off
// the decision path, already redacted. It has its own bounded buffer, so a
// store that is slow or away costs records, counted, and never a decision
// and never the local log.

const (
	shipBuffer        = 10000      // records waiting to be sent
	shipMaxBatchBytes = 512 * 1024 // stays under Studio's default request limit
	shipMaxBackoff    = 30 * time.Second
)

// HeaderShipInstance names the instance that sends a batch.
const HeaderShipInstance = "X-Verdict-Instance"

type shipper struct {
	url, apiKey, instance string
	client                *http.Client
	batch                 int
	interval              time.Duration
	log                   *slog.Logger
	metrics               *metrics

	ch     chan []byte
	stop   chan struct{} // closed by close: send what is left once, then end
	done   chan struct{}
	once   sync.Once
	failed bool // the last attempt failed; logged once per outage
}

func newShipper(target, environment, apiKey, instance string, client *http.Client, batch int, interval time.Duration, log *slog.Logger, m *metrics) (*shipper, error) {
	u, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	if environment != "" {
		q := u.Query()
		q.Set("environment", environment)
		u.RawQuery = q.Encode()
	}
	s := &shipper{
		url: u.String(), apiKey: apiKey, instance: instance, client: client, batch: batch, interval: interval, log: log, metrics: m,
		ch: make(chan []byte, shipBuffer), stop: make(chan struct{}), done: make(chan struct{}),
	}
	go s.run()
	return s, nil
}

// Write queues a record. It never waits.
func (s *shipper) Write(r Record) {
	b, err := json.Marshal(r)
	if err != nil || len(b) > shipMaxBatchBytes {
		s.metrics.inc("verdict_decision_ship_dropped_total", labels("reason", "too-large"))
		return
	}
	select {
	case s.ch <- b:
	default:
		s.metrics.inc("verdict_decision_ship_dropped_total", labels("reason", "buffer-full"))
	}
}

func (s *shipper) run() {
	defer close(s.done)
	tick := time.NewTicker(s.interval)
	defer tick.Stop()
	var pending [][]byte
	size := 0
	flush := func(final bool) bool {
		if len(pending) == 0 {
			return true
		}
		ok := s.send(pending, final)
		pending, size = nil, 0
		return ok
	}
	for {
		select {
		case b := <-s.ch:
			if len(pending) > 0 && size+len(b) > shipMaxBatchBytes {
				flush(false)
			}
			pending, size = append(pending, b), size+len(b)
			if len(pending) >= s.batch {
				flush(false)
			}
		case <-tick.C:
			flush(false)
		case <-s.stop:
			// Shutdown: one attempt for each batch that is buffered, and
			// none after the first that fails, so that a store that is
			// away does not hold the shutdown up.
			ok := true
			for ok {
				select {
				case b := <-s.ch:
					if len(pending) >= s.batch || (len(pending) > 0 && size+len(b) > shipMaxBatchBytes) {
						ok = flush(true)
					}
					pending, size = append(pending, b), size+len(b)
					continue
				default:
				}
				break
			}
			if ok {
				ok = flush(true)
			}
			if !ok {
				s.metrics.add("verdict_decision_ship_dropped_total", labels("reason", "shutdown"), float64(len(pending)+len(s.ch)))
			}
			return
		}
	}
}

// send delivers one batch. A batch the store cannot take now is tried
// again with growing pauses, while new records wait in the buffer; one the
// store refuses as malformed is dropped. With final set there is a single
// attempt. It reports whether the store took the batch.
func (s *shipper) send(records [][]byte, final bool) bool {
	body := append([]byte(`{"records":[`), bytes.Join(records, []byte(","))...)
	body = append(body, "]}"...)
	n := float64(len(records))
	backoff := time.Second
	for {
		retry, err := s.post(body)
		if err == nil {
			if s.failed {
				s.failed = false
				s.log.Info("decision records reach the store again")
			}
			s.metrics.add("verdict_decision_shipped_total", "", n)
			return true
		}
		s.metrics.inc("verdict_decision_ship_failures_total", "")
		if !s.failed {
			s.failed = true
			s.log.Warn("decision records could not be shipped; decisions and the local log are not affected", "error", err.Error())
		}
		if !retry || final {
			reason := "refused"
			if retry {
				reason = "shutdown"
			}
			s.metrics.add("verdict_decision_ship_dropped_total", labels("reason", reason), n)
			return false
		}
		select {
		case <-time.After(backoff):
		case <-s.stop:
			final = true
		}
		if backoff *= 2; backoff > shipMaxBackoff {
			backoff = shipMaxBackoff
		}
	}
}

// post sends the body once. retry says whether sending the same body
// again can succeed.
func (s *shipper) post(body []byte) (retry bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), s.client.Timeout+time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(HeaderShipInstance, s.instance)
	if s.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.apiKey)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return true, err
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	switch {
	case resp.StatusCode/100 == 2:
		return false, nil
	case resp.StatusCode == http.StatusBadRequest, resp.StatusCode == http.StatusRequestEntityTooLarge, resp.StatusCode == http.StatusUnsupportedMediaType:
		return false, fmt.Errorf("the decision store refused the batch (%d): %s", resp.StatusCode, msg)
	}
	return true, fmt.Errorf("the decision store answered %d: %s", resp.StatusCode, msg)
}

func (s *shipper) close() {
	s.once.Do(func() { close(s.stop) })
	<-s.done
}

// sinks writes each record to several sinks.
type sinks []DecisionSink

func (m sinks) Write(r Record) {
	for _, s := range m {
		s.Write(r)
	}
}
