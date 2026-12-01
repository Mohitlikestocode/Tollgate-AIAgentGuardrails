# 0001. C# for the control plane, Go for the data plane

- Status: accepted
- Date: 2026-12-02

## Context

Tollgate has two kinds of services. The control plane (`policy-api`, `rollout-controller`) holds business rules, validation and state machines. The data plane (`relay`, `gateway`, compiler, judge, SDK, CLI) holds many long-lived connections and sits on the hot path of every tool call.

## Decision

Write the control plane in C# (.NET 10 LTS, ASP.NET Core). Write the data plane in Go. Use Python only for machine learning.

## Trade-offs

- C# gives strong typing for rules and validation, and matches the Microsoft and Azure ecosystem. It is not the cheapest option for holding 100k connections.
- Go gives cheap goroutines, small static binaries, and RE2 regex, which cannot be attacked with slow patterns.
- Two main languages means two toolchains in CI. Shared protos and a shared conformance suite keep them in step.

## What would change this decision

If the control plane turns out to need the same speed as the data plane, or if one toolchain becomes too costly to maintain alone.
