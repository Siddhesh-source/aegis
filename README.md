# Seki

[![CI](https://github.com/Siddhesh-source/seki/actions/workflows/ci.yml/badge.svg?event=pull_request)](https://github.com/Siddhesh-source/seki/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**A distributed rate limiter in Go, Redis and PostgreSQL that says exactly how far it can be trusted.**

> **Status: early.** Several limits are decided in one step on [Redis](docs/ALGORITHMS.md), or on PostgreSQL where [nothing acknowledged may be lost](docs/CONSISTENCY.md). A node answers over REST, gRPC and the protocol of Envoy, and there are [SDKs](sdk) for four languages. When its store is away, each policy's [failure mode](docs/CONSISTENCY.md#5-failures) decides. [Progress](PHASE.md)

A limit kept in the memory of each server grows with every server you add. Seki keeps one count for all of them, and has an answer for the day that count is out of reach.

```mermaid
flowchart LR
  A[Service + SDK] --> N[Seki nodes]
  B[Envoy] --> N
  N -->|one atomic step| R[(Redis)]
  N -->|strict quotas| P[(PostgreSQL)]
  C[sekictl] --> K[Control plane] -.->|policy versions| N
```

## What makes it interesting

- **Every guarantee has its limits written down.** Redis can lose acknowledged writes in a failover, so the documents say what that costs, and a strict profile on PostgreSQL exists for quotas that cannot afford it.
- **Impossible policies are refused.** A Redis Cluster cannot decide atomically across hash slots. Seki says so when you save the policy.
- **Undoing a count is harder than it looks.** The obvious refund lets callers exceed their limit. [Here is why, and the rule that does not](docs/ALGORITHMS.md#8-giving-back).
- **Failure is a setting.** Each policy fails open, closed or to a local limit, and the answer says that it is degraded.
- **Claims need evidence.** CI refuses to call a ticket done while a requirement has no proof or a benchmark misses its target.

## Planned for v1

| | |
|---|---|
| **Algorithms** | Fixed window, token bucket, sliding window counter and log, leaky bucket, GCRA |
| **Policies** | Hierarchies, weights, several windows, shadow, canary, rollback |
| **Scale** | Hot keys, quota leases, several regions |
| **Fairness** | Work in progress, adaptive limits, priorities, fair shares |
| **Interfaces** | REST, gRPC, Envoy; SDKs for Go, Java, Python and TypeScript |
| **Operation** | Kubernetes, metrics, traces, runbooks, signed releases |

One node answered [11,000 decisions a second](bench/results/B06.json) for ten minutes, three times, with [not one admission too many](bench/results/B08.json). Three nodes did [87%](bench/results/B09.json) of three times the work of one. All of it ran on one laptop.

**One target is missed:** 99% of decisions should take at most 5 ms, and the median of three runs was [5.8 ms](bench/results/B07.json). v1 does not ship until that is met. [All targets](bench/targets.json)

## Documents

| Read | To learn |
|---|---|
| [Guide](docs/GUIDE.md) | How to protect an endpoint in 15 minutes, in Go, Python, TypeScript or Java |
| [Specification](docs/DISTRIBUTED_RATE_LIMITER_V1.md) · [Scope](docs/SCOPE.md) | What v1 must be |
| [Design](docs/DESIGN.md) | How the parts fit, scale and change |
| [Algorithms](docs/ALGORITHMS.md) | What each one promises and costs |
| [Consistency and failure](docs/CONSISTENCY.md) | What holds, when, and what does not |
| [API](docs/API.md) | Requests, answers, SDKs, Envoy |
| [Threat model](docs/THREAT_MODEL.md) · [Operations](docs/OPERATIONS.md) | Attacks, targets, alarms, recovery |
| [Proof](docs/PROOF.md) · [Traceability](docs/TRACEABILITY.md) | How claims are tested, and which are proven |
| [Decisions](docs/DECISIONS.md) · [References](docs/REFERENCES.md) | Why it is like this, and what it learned from others |
| [Phases](PHASE.md) · [Rules](RULES.md) · [Contributing](CONTRIBUTING.md) | How it is built |

## Try it

You need Go and Docker. The [example](examples/dev) allows 3 logins an hour for each user, and 10 requests an hour for each tenant.

```console
$ docker run -d -p 127.0.0.1:6379:6379 redis:8.12.2 redis-server --maxmemory-policy noeviction
$ go run ./cmd/seki -config examples/dev/seki.json
```

Ask four times. The fourth answer is a refusal:

```console
$ curl localhost:8080/v1/decisions -H 'Authorization: Bearer seki_example' \
    -d '{"descriptors": {"tenant": "t-7", "user": "u-42", "endpoint": "login"}}'
```

The example has no TLS and a credential that everybody knows. [Operations](docs/OPERATIONS.md#7-configuration) describes a real node.

## License

[MIT](LICENSE)
