# 0010. The compiler speaks HTTP and JSON for now

- Status: accepted
- Date: 2026-12-02

## Context

ADR 0008 says `policy-api` calls the Go compiler over gRPC. gRPC needs generated code in two languages and a plugin toolchain that is not set up yet. `policy-api` must stop parsing policy YAML itself, because a second parser (C#) reads numbers and booleans differently from the Go one and stores the wrong JSON.

## Decision

The compiler runs as a small HTTP service with two calls: `POST /v1/check` (validate a policy and return its fields and JSON) and `POST /v1/build` (sign a bundle). `policy-api` sends the raw text and stores what comes back. The call moves to gRPC when generated proto code is in place. The messages stay the same.

Limits we chose, with the reason:

- Policy text: 64 KB. Real policies are a few hundred bytes. The limit only stops abuse.
- Regex length: 1000 characters. Same reason.
- Rule key: 2 to 63 characters, lowercase letters, digits and dashes. It is used in URLs and file names.
- Bundle version: below 2^53, so the browser console can hold it exactly.

## Trade-offs

- One parser for policies, so the control plane and every client agree on what a policy means.
- The compiler requires a bearer token on `/v1/check` and `/v1/build`, because it signs whatever it is given (ADR 0011).
- A network hop on every publish, and the compiler becomes a dependency of `policy-api`. If it is down, nothing is saved and the caller gets a clear 503.
- Regexes are limited to the part of RE2 that Go and .NET treat the same way. Named groups, `\Q..\E` and `\p{..}` are refused for now.

## What would change this decision

Measured publish latency that matters, or the need to share the compiler as a library inside `policy-api`.
