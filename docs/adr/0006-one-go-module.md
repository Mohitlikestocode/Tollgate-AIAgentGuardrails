# 0006. One Go module for the whole repo

- Status: accepted
- Date: 2026-12-02

## Context

The compiler is shared by the gateway and the SDK, and generated proto code is shared by every Go component. Separate modules per service would need `replace` lines or a `go.work` file, and Docker builds that do not copy `go.work` would break.

## Decision

Use one `go.mod` at the repo root. Each Go component is a package folder (`services/relay`, `sdks/go`, `cli`). The module path `github.com/tollgate/tollgate` is a placeholder and changes to the real repository path before the first public push.

## Trade-offs

- One dependency set and one `go test ./...` for everything.
- The Go SDK pulls the same dependency list as the services until we split it out. Split `sdks/go` into its own module before v1.0 if its weight matters to users.

## What would change this decision

The SDK needing a stricter, smaller dependency list than the services.
