# Scope of v1

**[`DISTRIBUTED_RATE_LIMITER_V1.md`](DISTRIBUTED_RATE_LIMITER_V1.md) is the specification, and all of it is required for v1.** This page is the short version. If the two disagree, the specification wins.

Status: **design and scaffold.** Nothing is proven yet. [`TRACEABILITY.md`](TRACEABILITY.md) shows the state of every requirement.

## The product

Aegis is a rate limiter that other services call. It answers one question: *may this caller do this now?* Another team should be able to run it, trust its stated limits, and know what happens when parts of it fail.

## What v1 contains

| Area | In v1 | Ticket |
|---|---|---|
| Foundations | Reference models, bound checker, load rig, threat model | T1 |
| Algorithms | Fixed window, token bucket, sliding window counter, sliding window log, leaky bucket, GCRA | T2 |
| Policies | Descriptors, hierarchy, weights, several windows, exemptions | T3 |
| Correctness | Redis alone, with failover and as a cluster; PostgreSQL as strict backend; safe retries | T3 |
| Service | REST, gRPC, batches, tokens, TLS, metrics, traces, logs | T4 |
| Resilience | Fail open, fail closed, local fallback, breaker, load shedding, limits on new keys | T5 |
| Control plane | Versions, roles, audit, rollback, shadow, canary, command line tool | T6 |
| Integration | SDKs for Go, Java, Python and TypeScript; Go middleware; Envoy | T7 |
| Scale | Hot keys, hybrid limits, quota leases, limits on work in progress | T8 |
| Fairness and regions | Several regions, adaptive limits, priorities, fair shares | T9 |
| Release | Kubernetes, Helm, signed images, dashboards, recovery, 24-hour soak, audit | T10 |

The tickets are in [`PHASE.md`](../PHASE.md).

## Targets

Proposed by the specification or by us. None is a result. The complete list, which CI reads, is [`bench/targets.json`](../bench/targets.json).

| Quality | Target |
|---|---|
| Throughput of one node | At least 10,000 decisions a second |
| P99 of a decision, same region | Below 5 ms |
| Too many admitted, exact algorithms, healthy state | 0 |
| Availability of correct decisions | 99.99% |
| Policy change on every node | Within 5 seconds |

A target may change only by a decision in [`DECISIONS.md`](DECISIONS.md) that the owner approves. It may never change to fit a result quietly.

## Not in v1

| Out | Why |
|---|---|
| Billing and exact metering | Limits may refuse early or lose state. Money may not |
| Business rules of the caller, such as "at most 4 bookings per account" | They belong in the caller's database transaction |
| Protection from network floods | That belongs to the network edge |
| A polished web console | The specification asks for working management, not a custom UI |
| Kafka, AI-driven limits | No requirement needs them |

## First user

[`tatkal-booking-engine`](https://github.com/Siddhesh-source/tatkal-booking-engine), where each server counts alone today. It can start after T5 with a Redis it already has. That trial is useful feedback and **not a release:** nothing is v1 until the whole gate in the specification (§17) passes.
