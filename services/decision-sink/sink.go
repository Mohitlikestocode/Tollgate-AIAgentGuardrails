// Package decisionsink moves decisions from the queue into the stores (Scale mode, ADR 0015).
//
// The relay puts every accepted decision on a queue. This service reads the queue in a consumer group and hands each
// batch to its writers: Postgres, which the canary judge and `tg tail` read, and ClickHouse, which holds the long
// history. Delivery is at least once: a batch is acknowledged on the queue only after every writer took it.
// ClickHouse removes repeats by the message's partition and offset. Postgres can keep a repeat after a crash.
package decisionsink

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/tollgate/tollgate/services/relay"
	"github.com/twmb/franz-go/pkg/kgo"
)

// Record is a decision with where it came from in the queue.
type Record struct {
	relay.DecisionRecord
	Partition int32
	Offset    int64
}

// Writer stores a batch. It returns an error when it could not store the whole batch, and the batch is then offered again.
type Writer interface {
	Name() string
	Write(ctx context.Context, batch []Record) error
}

// Config says how to read the queue.
type Config struct {
	Brokers  []string
	Topic    string
	Group    string
	MaxBatch int           // most records per write, default 500
	Retry    time.Duration // pause after a failed write, default 2s
	Logger   *slog.Logger
}

// Stats counts what the sink did.
type Stats struct {
	Written  int64
	Skipped  int64 // messages that were not a valid decision
	Failures int64 // failed writes that were retried
}

// Sink is a running consumer.
type Sink struct {
	cfg                      Config
	cl                       *kgo.Client
	writers                  []Writer
	written, skipped, failed atomic.Int64
}

// New connects a consumer. Offsets are only committed by the sink, after the writers succeed.
func New(cfg Config, writers ...Writer) (*Sink, error) {
	if len(cfg.Brokers) == 0 || cfg.Topic == "" || cfg.Group == "" {
		return nil, errors.New("the sink needs brokers, a topic and a consumer group")
	}
	if len(writers) == 0 {
		return nil, errors.New("the sink needs at least one writer")
	}
	if cfg.MaxBatch <= 0 {
		cfg.MaxBatch = 500
	}
	if cfg.Retry <= 0 {
		cfg.Retry = 2 * time.Second
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	cl, err := kgo.NewClient(
		kgo.SeedBrokers(cfg.Brokers...),
		kgo.ConsumerGroup(cfg.Group),
		kgo.ConsumeTopics(cfg.Topic),
		kgo.DisableAutoCommit(),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()),
	)
	if err != nil {
		return nil, err
	}
	return &Sink{cfg: cfg, cl: cl, writers: writers}, nil
}

// Snapshot returns the counters so far.
func (s *Sink) Snapshot() Stats {
	return Stats{Written: s.written.Load(), Skipped: s.skipped.Load(), Failures: s.failed.Load()}
}

// Close leaves the consumer group.
func (s *Sink) Close() { s.cl.Close() }

// Run reads until the context ends.
func (s *Sink) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		fetches := s.cl.PollRecords(ctx, s.cfg.MaxBatch)
		if ctx.Err() != nil {
			return nil
		}
		for _, e := range fetches.Errors() {
			s.cfg.Logger.Error("reading the queue failed", "topic", e.Topic, "partition", e.Partition, "err", e.Err)
		}
		var raw []*kgo.Record
		fetches.EachRecord(func(r *kgo.Record) { raw = append(raw, r) })
		if len(raw) == 0 {
			continue
		}
		batch, skipped := Decode(raw)
		if skipped > 0 {
			s.skipped.Add(int64(skipped))
			s.cfg.Logger.Warn("skipped messages that were not decisions", "count", skipped)
		}
		if err := s.writeAll(ctx, batch); err != nil {
			return nil // the context ended while retrying
		}
		if err := s.cl.CommitRecords(ctx, raw...); err != nil && ctx.Err() == nil {
			s.cfg.Logger.Error("committing offsets failed. The batch may be read again", "err", err)
		}
		s.written.Add(int64(len(batch)))
	}
	return nil
}

// writeAll gives the batch to every writer, retrying a failing writer until it succeeds or the context ends.
func (s *Sink) writeAll(ctx context.Context, batch []Record) error {
	if len(batch) == 0 {
		return nil
	}
	for _, w := range s.writers {
		for {
			err := w.Write(ctx, batch)
			if err == nil {
				break
			}
			s.failed.Add(1)
			s.cfg.Logger.Error("a writer failed. Retrying", "writer", w.Name(), "err", err)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(s.cfg.Retry):
			}
		}
	}
	return nil
}

// Decode reads queue messages. A message that is not a valid decision is counted and left out, so one bad message can
// never block the queue.
func Decode(raw []*kgo.Record) (out []Record, skipped int) {
	for _, r := range raw {
		var d relay.DecisionRecord
		if err := json.Unmarshal(r.Value, &d); err != nil || d.TenantID == "" || d.EnvironmentID == "" || d.Time.IsZero() {
			skipped++
			continue
		}
		d.DecisionEvent = relay.SanitizeDecision(d.DecisionEvent)
		if relay.ValidateDecision(d.DecisionEvent) != nil {
			skipped++
			continue
		}
		out = append(out, Record{DecisionRecord: d, Partition: r.Partition, Offset: r.Offset})
	}
	return out, skipped
}
