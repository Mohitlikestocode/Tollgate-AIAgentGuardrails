# 0003. Kafka API, not a specific product

- Status: accepted
- Date: 2026-12-02

## Context

Scale mode needs an event bus for change events and decision events. We do not want to be tied to one vendor.

## Decision

Code against the Kafka API only. Use Redpanda locally and Azure Event Hubs (Kafka endpoint) in Azure. Lite mode does not use a bus at all. It uses a Postgres outbox and LISTEN/NOTIFY behind the same `ChangeFeed` interface.

## Trade-offs

- One client library works in every environment.
- We only use the common subset of Kafka features, so some vendor-specific tricks are off the table.

## What would change this decision

A required feature that Event Hubs or Redpanda does not support through the Kafka API.
