# Tollgate

Safe rollouts for AI agent guardrails. A rule change runs quietly first (shadow mode), then reaches 1%, 5%, 25% and 100% of agents. Statistical checks at each step pause and undo a bad change by themselves, and Change Insights ranks which change caused an incident.

Status: Phase 0 (skeleton). Nothing here is a working product yet. No performance numbers are published until they exist in `bench/results/`.

## Try it

```
make doctor     # check your tools
make up         # start Lite mode (Postgres only for now)
make test       # run all tests (needs make up first: the database tests must run, not skip)
make down       # stop and remove everything
```

Frontend (works with mock data, no backend needed):

```
cd web && npm i && npm run dev
```

## Layout

| Path | What |
|---|---|
| `proto/` | `tollgate.v1` gRPC definitions, checked by `buf lint` |
| `services/` | `policy-api`, `rollout-controller` (C#); `compiler`, `relay`, `gateway`, `canary-judge`, `insights-ingest` (Go); `classifier`, `insights-ranker` (Python) |
| `sdks/` | Go, .NET and Python clients |
| `cli/` | `tg` command line tool |
| `web/` | Console and website (Vite, React, TypeScript) |
| `deploy/` | Docker Compose (Lite mode), Helm, Argo CD, Terraform |
| `docs/adr/` | One short decision record per design choice |

The full plan is in `SPEC.md`.

## Tools you need

Docker, Go 1.24+, .NET 10 SDK, Python 3.11+ with `pip install -r requirements-dev.txt`, Node 20+, `buf` and `make`. On Windows use Git Bash or WSL.

## License

Apache-2.0 for the core. The files in `web/src/components/reactbits/` are React Bits components and keep their own license headers. They are not part of the Apache core.
