//go:build scale

package decisionsink

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tollgate/tollgate/services/relay"
	"github.com/twmb/franz-go/pkg/kgo"
)

// Runs against a real Redpanda and ClickHouse. Set TG_TEST_KAFKA (for example 127.0.0.1:19092) and
// TG_TEST_CLICKHOUSE (for example http://tg:tgpw@127.0.0.1:18123) and run: go test -tags scale ./services/decision-sink/
func rigs(t *testing.T) (broker string, ch ClickHouseWriter) {
	t.Helper()
	broker, chURL := os.Getenv("TG_TEST_KAFKA"), os.Getenv("TG_TEST_CLICKHOUSE")
	if broker == "" || chURL == "" {
		t.Skip("set TG_TEST_KAFKA and TG_TEST_CLICKHOUSE")
	}
	u, err := url.Parse(chURL)
	if err != nil {
		t.Fatal(err)
	}
	pw, _ := u.User.Password()
	ch = ClickHouseWriter{URL: u.Scheme + "://" + u.Host, Database: "tollgate_it", User: u.User.Username(), Password: pw}
	if err := ch.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	return broker, ch
}

func chCount(t *testing.T, ch ClickHouseWriter, where string, final bool) int {
	t.Helper()
	f := ""
	if final {
		f = " FINAL"
	}
	q := fmt.Sprintf("SELECT count() FROM %s.decisions%s WHERE %s", ch.Database, f, where)
	req, _ := http.NewRequest("POST", ch.URL+"/?query="+url.QueryEscape(q), nil)
	req.SetBasicAuth(ch.User, ch.Password)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	var n int
	fmt.Sscanf(strings.TrimSpace(string(b)), "%d", &n)
	return n
}

func TestDecisionsFlowFromTheRelaySinkThroughRedpandaIntoClickHouse(t *testing.T) {
	broker, ch := rigs(t)
	topic := fmt.Sprintf("tollgate.decisions.it%d", time.Now().UnixNano()%1e9)
	env := fmt.Sprintf("00000000-0000-4000-8000-%012d", time.Now().UnixNano()%1e12)
	ks, err := relay.NewKafkaSink([]string{broker}, topic)
	if err != nil {
		t.Fatal(err)
	}
	defer ks.Close()
	p := relay.Principal{TenantID: "00000000-0000-4000-8000-000000000001", EnvironmentID: env}

	const batches, perBatch = 20, 50
	for b := 0; b < batches; b++ {
		evs := make([]relay.DecisionEvent, perBatch)
		for i := range evs {
			evs[i] = event("allow")
			evs[i].TraceID = fmt.Sprintf("tr-%d-%d", b, i)
		}
		if err := ks.InsertDecisions(context.Background(), p, evs, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// One message that is not a decision must not stop the others.
	junk, _ := kgo.NewClient(kgo.SeedBrokers(broker), kgo.DefaultProduceTopic(topic))
	if err := junk.ProduceSync(context.Background(), &kgo.Record{Value: []byte("not json")}).FirstErr(); err != nil {
		t.Fatal(err)
	}
	junk.Close()

	sink, err := New(Config{Brokers: []string{broker}, Topic: topic, Group: topic + "-g", Logger: discard()}, ch)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = sink.Run(ctx); close(done) }()

	want := batches * perBatch
	deadline := time.Now().Add(60 * time.Second)
	for chCount(t, ch, "environment_id = '"+env+"'", true) != want {
		if time.Now().After(deadline) {
			t.Fatalf("expected %d rows, ClickHouse has %d (sink: %+v)", want, chCount(t, ch, "environment_id = '"+env+"'", true), sink.Snapshot())
		}
		time.Sleep(300 * time.Millisecond)
	}
	if s := sink.Snapshot(); s.Written != int64(want) || s.Skipped != 1 {
		t.Fatalf("%+v", s)
	}
	cancel()
	<-done
	sink.Close()

	// A second consumer in the same group starts where the first stopped: nothing is read again.
	again, err := New(Config{Brokers: []string{broker}, Topic: topic, Group: topic + "-g", Logger: discard()}, ch)
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel2()
	_ = again.Run(ctx2)
	again.Close()
	if s := again.Snapshot(); s.Written != 0 {
		t.Fatalf("committed messages were read again: %+v", s)
	}

	// Writing the same batch twice, as a crash before the commit would, leaves one row for each message after the merge.
	rows := []Record{{DecisionRecord: relay.DecisionRecord{TenantID: p.TenantID, EnvironmentID: env, Time: time.Now(), DecisionEvent: event("deny")}, Partition: 9, Offset: 1}}
	for i := 0; i < 2; i++ {
		if err := ch.Write(context.Background(), rows); err != nil {
			t.Fatal(err)
		}
	}
	if n := chCount(t, ch, "environment_id = '"+env+"' AND src_partition = 9", true); n != 1 {
		t.Fatalf("a repeated message must count once with FINAL, got %d", n)
	}
}
