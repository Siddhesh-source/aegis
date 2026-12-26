# Proof

How claims are tested and measured. Accepted results are in [`bench/results`](../bench/results). [`RULES.md`](../RULES.md) §5 makes this binding, and `go run ./cmd/repocheck` enforces the parts a program can check.

## 1. Kinds of test

| Kind | Rule |
|---|---|
| Model | A plain Go model and the real backend agree on random steps |
| Bound | A checker reads every admission with its backend time and looks for a stretch above the bound |
| Fuzz | Requests, descriptors, policies, and state transitions |
| Race | `go test -race ./...` on every pull request |
| Integration | Real Redis, Redis Cluster and PostgreSQL in containers. Never a stand-in |
| Contract | One set of cases for REST, gRPC and all SDKs. The protocol of Envoy has its own, and a real Envoy |
| Chaos | Kill, freeze, slow, cut off, shift the clock |
| Guard | Remove a safety rule; a named test must fail |

A test that needs a service **fails** without it in CI. It never skips.

## 2. Acceptance scenarios

| ID | Scenario | Expected | Ticket |
|---|---|---|---|
| A01 | 1,000 concurrent requests on a fresh fixed quota of 100 | Exactly 100 admitted | T2 |
| A02 | Several nodes, and more added | The limit does not multiply | T4 |
| A03 | Timeout after the backend counted | Follows [`CONSISTENCY.md`](CONSISTENCY.md) §4 | T3 |
| A04 | A policy across cluster slots | Compensated, or refused on saving | T3 |
| A05 | Backend cut off or slow | Failure mode, in time, `degraded` | T5 |
| A06 | Redis primary fails over | Recovery; lost quota measured | T3 |
| A07 | Policy change under load | No mixed version; equal in 5 s | T6 |
| A08 | A node is killed | Others go on; leases recover | T8 |
| A09 | 10 times the designed load | Controlled refusal, bounded memory, recovery | T5 |
| A10 | Millions of new keys | Bounded; hard quotas hold | T5 |
| A11 | 24-hour soak | No growth; stable latency | T10 |
| A12 | Leases contested during a regional partition | Within the bound; none used twice | T9 |
| A13 | Clock skewed and set back | No quota created | T2 |
| A14 | High and low priority, noisy tenant | Measured isolation | T9 |
| A15 | Adaptive limit, swinging load | Stable; ceiling holds | T9 |
| A16 | Shadow and canary | Nothing enforced by mistake; stable cohort; rollback | T6 |
| A17 | Kubernetes scaling and rolling update | Guarantees hold | T10 |
| A18 | Four SDKs and a real Envoy | Same results, end to end | T7 |
| A19 | Backup, restore, region recovery | Within the stated times | T10 |

## 3. Benchmarks

Targets are data: [`bench/targets.json`](../bench/targets.json). Results are files in `bench/results/`, described in [`bench/README.md`](../bench/README.md).

1. **Say what is asked before measuring.** The target is committed before the result.
2. **Load arrives on a schedule,** whether or not the last answer came. Latency counts from the scheduled moment. Otherwise a slow server hides its own delays.
3. **Prove the rig first.** It must offer three times the target load to an empty server (B01).
4. **At least three runs.** The median counts, and all are published.
5. **Record** commit, hardware, versions, topology, workload, duration, offered and achieved load, command and raw output.
6. **Even and skewed traffic,** both. One hot key is the normal case for a rate limiter.
7. **Correctness runs along.** The bound checker reads every load test. A fast run that admits too many has failed.
8. **Regression:** more than 10% worse than the last accepted result on the same profile blocks the merge.
9. **Check the rig before you believe a latency.** `late_p99_ns` in the raw output is how late the rig itself was. When it is a large part of P99, the run says more about the machine than about Seki, and does not count for a latency target.
10. **Report misses.** A ticket with a missed target stays open.

Every report also has P50, P95, P99 and P99.9, CPU, memory for each active key, backend operations and allocations for each decision, and cost for a million decisions.

**Shared CI runners are too noisy for these numbers.** They catch broken benchmarks and large jumps. Accepted results come from a declared machine.
