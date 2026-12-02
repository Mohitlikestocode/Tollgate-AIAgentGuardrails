# Scale mode

Scale mode is Lite mode plus three things: a queue for decisions (Redpanda), a store for the long history (ClickHouse), and
a cache that relays share (Valkey). It also adds a Helm chart so it can run on Kubernetes. The reasons are in
[ADR 0015](adr/0015-scale-mode.md).

## Run it on one machine

```
make up-scale
```

This starts everything in Lite mode and adds Redpanda, ClickHouse, Valkey and the decision sink. The relay then sends
decisions to the queue, and the sink writes them to Postgres and ClickHouse.

To see it work, create an SDK key with `tg keys create`, send a batch to the relay, and count the rows in both stores:

```
curl -s -u tollgate:$TG_CLICKHOUSE_PASSWORD "http://127.0.0.1:18123/?query=SELECT%20count()%20FROM%20tollgate.decisions%20FINAL"
tg tail -project support -env prod -once
```

## What happens to a decision

1. A gateway or SDK sends a batch to the relay (`POST /v1/decisions`).
2. The relay cleans and checks each decision, stamps the time, and puts the batch on the queue. It answers 202 only after the
   queue has it on every in-sync replica.
3. The sink reads the queue and writes the batch to Postgres and to ClickHouse. It commits the offset after both took it.
4. If a store is down, the sink keeps retrying and the queue keeps the decisions.

## Kubernetes

The chart is in `deploy/helm/tollgate`. One entry in `values.yaml` for each service, one template for all of them.

```
kind create cluster --config deploy/kind/kind-config.yaml --name tollgate
helm install tollgate deploy/helm/tollgate \
  --set secrets.postgresAppPassword=... --set secrets.postgresRelayPassword=... --set secrets.adminToken=... \
  --set secrets.compilerToken=... --set secrets.judgeToken=... --set secrets.clickhousePassword=...
```

Use letters and numbers in the database passwords, because they are placed in connection strings.

Argo CD: `deploy/argocd/tollgate-app.yaml`. KEDA: set `keda.enabled=true` (relays scale on open connections, the sink on queue
lag). Prometheus metrics: relay on port 9102, sink on 8085. A Grafana dashboard is in `deploy/observability/`.

**Honest status of the chart.** It has been rendered and checked by a test (`go test ./deploy/helm/`) that parses every
document and checks labels, selectors, secrets, probes, security settings and metric names. It has not been installed on a
real cluster, because `kind` and `helm` are not on the development machine. Treat it as unproven on a cluster until that run
is recorded.

## What was measured

See `bench/results/`. The one Scale result so far is 25,000 open streams against one relay replica, on one machine where the
load generator, the relay and the rest of the stack all ran together. Read the `limits` list in the file before quoting it.
Nothing here is a claim about 100,000 connections. That is the Phase 6 goal.

## Tests that need the real services

```
TG_TEST_KAFKA=127.0.0.1:19092 TG_TEST_CLICKHOUSE=http://user:password@127.0.0.1:18123 go test -tags scale ./services/decision-sink/
TG_TEST_VALKEY=127.0.0.1:16379 go test ./services/relay/ -run Valkey
```

Without those variables the tests skip, so `go test ./...` always works.
