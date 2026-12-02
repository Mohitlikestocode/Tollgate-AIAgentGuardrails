package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

// DecisionRecord is one decision as it travels through the queue in Scale mode. The relay fills the tenant,
// the environment and the time from the key and its own clock, exactly as it does when it writes to Postgres.
type DecisionRecord struct {
	TenantID      string    `json:"tenantId"`
	EnvironmentID string    `json:"environmentId"`
	Time          time.Time `json:"time"`
	DecisionEvent
}

// EncodeRecords turns a batch into queue records.
func EncodeRecords(p Principal, events []DecisionEvent, now time.Time) []DecisionRecord {
	out := make([]DecisionRecord, 0, len(events))
	for _, e := range events {
		out = append(out, DecisionRecord{TenantID: p.TenantID, EnvironmentID: p.EnvironmentID, Time: now.UTC(), DecisionEvent: e})
	}
	return out
}

// KafkaSink sends decisions to a Kafka compatible queue (Redpanda in Scale mode) instead of writing them to Postgres.
// A batch is acknowledged only after every in-sync replica has it, so a 202 from the relay still means
// "this will not be lost". The key is the environment, so one environment's decisions stay in order on one partition.
type KafkaSink struct {
	cl    *kgo.Client
	topic string
}

// NewKafkaSink connects a producer. The chart creates the topic. In development the broker creates it on first use.
func NewKafkaSink(brokers []string, topic string) (*KafkaSink, error) {
	if len(brokers) == 0 || topic == "" {
		return nil, errors.New("a queue sink needs brokers and a topic")
	}
	cl, err := kgo.NewClient(
		kgo.SeedBrokers(brokers...),
		kgo.DefaultProduceTopic(topic),
		kgo.RequiredAcks(kgo.AllISRAcks()),
		kgo.AllowAutoTopicCreation(),
		kgo.ProducerLinger(5*time.Millisecond),
		kgo.RecordRetries(5),
	)
	if err != nil {
		return nil, err
	}
	return &KafkaSink{cl: cl, topic: topic}, nil
}

// Close stops the producer.
func (k *KafkaSink) Close() { k.cl.Close() }

// InsertDecisions implements Sink.
func (k *KafkaSink) InsertDecisions(ctx context.Context, p Principal, events []DecisionEvent, now time.Time) error {
	recs := EncodeRecords(p, events, now)
	msgs := make([]*kgo.Record, 0, len(recs))
	for _, r := range recs {
		b, err := json.Marshal(r)
		if err != nil {
			return fmt.Errorf("encoding a decision: %w", err)
		}
		msgs = append(msgs, &kgo.Record{Key: []byte(r.EnvironmentID), Value: b})
	}
	return k.cl.ProduceSync(ctx, msgs...).FirstErr()
}
