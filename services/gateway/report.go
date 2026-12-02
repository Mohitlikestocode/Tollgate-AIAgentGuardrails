package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tollgate/tollgate/services/relay"
)

// Reporter sends decisions to the relay in batches. A tool call never waits for it: events go into a
// bounded queue, and if the queue is full the oldest are dropped and counted, so a slow relay cannot slow agents.
type Reporter struct {
	relayURL string
	key      string
	client   *http.Client
	log      *slog.Logger
	queue    chan relay.DecisionEvent
	dropped  atomic.Int64
	sent     atomic.Int64
	flush    time.Duration
	batch    int // events per request. Halved when the relay says a request was too large.
}

// NewReporter makes a reporter. queueSize and flush are limits and intervals we chose, not measured values.
func NewReporter(relayURL, sdkKey string, queueSize int, flush time.Duration, log *slog.Logger) *Reporter {
	if queueSize <= 0 {
		queueSize = 10000
	}
	if flush <= 0 {
		flush = time.Second
	}
	if log == nil {
		log = slog.Default()
	}
	return &Reporter{
		relayURL: strings.TrimRight(relayURL, "/"), key: sdkKey, log: log, flush: flush,
		client: &http.Client{Timeout: 10 * time.Second},
		queue:  make(chan relay.DecisionEvent, queueSize),
		batch:  relay.MaxDecisionBatch,
	}
}

// Record queues an event without blocking.
func (r *Reporter) Record(e relay.DecisionEvent) {
	for {
		select {
		case r.queue <- e:
			return
		default:
			select {
			case <-r.queue: // full: make room by dropping the oldest
				r.dropped.Add(1)
			default:
			}
		}
	}
}

// Dropped is how many events were lost to a full queue. Sent is how many the relay accepted.
func (r *Reporter) Dropped() int64 { return r.dropped.Load() }
func (r *Reporter) Sent() int64    { return r.sent.Load() }

// Run sends batches until ctx ends, then makes one last try to send what is left.
func (r *Reporter) Run(ctx context.Context) {
	tick := time.NewTicker(r.flush)
	defer tick.Stop()
	var pending []relay.DecisionEvent
	failures := 0
	for {
		select {
		case <-ctx.Done():
			final, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			pending = r.drain(pending)
			_ = r.send(final, pending)
			cancel()
			return
		case e := <-r.queue:
			pending = append(pending, e)
			if len(pending) < r.batch {
				continue
			}
		case <-tick.C:
		}
		pending = r.drain(pending)
		for len(pending) > 0 {
			n := min(len(pending), r.batch)
			err := r.send(ctx, pending[:n])
			if errors.Is(err, errTooLarge) {
				// Many long names can make a batch bigger than the relay accepts. Send smaller ones. A single event
				// that is still too large can never be stored, so it is dropped rather than retried forever.
				if n == 1 {
					r.dropped.Add(1)
					pending = pending[1:]
				} else {
					r.batch = max(1, n/2)
				}
				continue
			}
			if err != nil {
				failures++
				r.log.Warn("could not send decisions, will retry", "err", err, "queued", len(pending))
				// Keep the batch, but never hold more than the queue size: the oldest go first.
				if over := len(pending) - cap(r.queue); over > 0 {
					pending = pending[over:]
					r.dropped.Add(int64(over))
				}
				select {
				case <-ctx.Done():
				case <-time.After(time.Duration(min(failures, 10)) * 200 * time.Millisecond):
				}
				break
			}
			failures = 0
			r.sent.Add(int64(n))
			pending = pending[n:]
		}
	}
}

var errTooLarge = errors.New("the relay says the request is too large")

func (r *Reporter) drain(pending []relay.DecisionEvent) []relay.DecisionEvent {
	for {
		select {
		case e := <-r.queue:
			pending = append(pending, e)
		default:
			return pending
		}
	}
}

func (r *Reporter) send(ctx context.Context, events []relay.DecisionEvent) error {
	if len(events) == 0 {
		return nil
	}
	body, err := json.Marshal(map[string]any{"decisions": events})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.relayURL+"/v1/decisions", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.key)
	req.Header.Set("Content-Type", "application/json")
	res, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, res.Body)
	if res.StatusCode == http.StatusRequestEntityTooLarge {
		return errTooLarge
	}
	if res.StatusCode == http.StatusBadRequest {
		// The relay will never accept this batch. Dropping it is better than retrying forever.
		r.dropped.Add(int64(len(events)))
		r.log.Error("the relay refused a batch of decisions, dropping it", "count", len(events))
		return nil
	}
	if res.StatusCode != http.StatusAccepted {
		return fmt.Errorf("relay answered %s", res.Status)
	}
	return nil
}
