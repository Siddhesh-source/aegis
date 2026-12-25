# Decisions

Newest last. A decision is never rewritten; a later one replaces it. "Owner" means that the owner decided or approved it.

### D-001 · The specification is the scope
2026-12-25 · Owner
All of [`DISTRIBUTED_RATE_LIMITER_V1.md`](DISTRIBUTED_RATE_LIMITER_V1.md) is required for v1. The smaller, staged draft before it is withdrawn.
**Cost:** no public version until everything is proven.

### D-002 · A service, not a package
2026-12-25 · Owner
Several products share one limiter and change limits without a release.
**Cost:** a network hop. For one product alone, a package would be enough.

### D-003 · One program with two roles
2026-12-25 · Proposed
**Options:** separate services for data and control plane; one program.
**Choice:** one program, run in either role. Same isolation at run time, one build.

### D-004 · Time comes from the backend
2026-12-25 · Proposed
**Options:** node clocks; backend clock.
**Choice:** backend. A wrong node clock must not change anyone's limit.
**Cost:** a jump of that clock matters ([`ALGORITHMS.md`](ALGORITHMS.md) §1).

### D-005 · Redis Cluster instead of our own sharding
2026-12-25 · Proposed
**Options:** place keys ourselves over plain servers; Redis Cluster.
**Choice:** Cluster. The specification requires it, and it moves keys with their contents.
**Cost:** atomic only within one slot, so policies name a partition.

### D-006 · PostgreSQL is the second backend and the strict one
2026-12-25 · Proposed
**Options:** `WAIT` on Redis; a consensus store such as etcd; PostgreSQL.
**Choice:** PostgreSQL. Redis itself says that `WAIT` is not enough. We need PostgreSQL for policies anyway, and its transactions span any keys.
**Cost:** much slower, and it refuses when it cannot be sure.

### D-007 · Atomic or compensated, never pretended
2026-12-25 · Proposed
A policy says which accounting it needs. Atomic policies that a cluster cannot run are refused on saving.
**Cost:** users must learn about partitions.

### D-008 · Fallback in the node and in the SDK
2026-12-25 · Proposed
**Options:** only in the SDK; in both.
**Choice:** both, with one rule: the node covers a lost backend, the SDK covers lost nodes. Envoy has no SDK, so the node must be able to do it.
**Cost:** shares must add up over both.

### D-009 · Checks are repeated only with a request ID
2026-12-25 · Proposed
At most once, within the same deadline.
**Cost:** a stored answer for 60 seconds for each such request.

### D-010 · The leaky bucket polices
2026-12-25 · Proposed
Shaping would hold other people's requests in our memory. The specification allows either.

### D-011 · A refusal is a successful answer
2026-12-25 · Proposed
`200` with `allowed: false`. Only the middleware speaks `429`.

### D-012 · Targets and evidence are checked by a program
2026-12-25 · Proposed
**Options:** a review checklist; a program in CI.
**Choice:** `repocheck`. A ticket cannot be marked Done while one of its requirements lacks evidence or one of its targets lacks a passing result.
**Cost:** it proves that evidence exists and that numbers pass, not that the evidence is good. Review does that.

### D-013 · Documents and targets are approved
2026-12-25 · Owner
Approves D-003 to D-012 and every target in [`bench/targets.json`](../bench/targets.json).

### D-014 · Everything on AWS fits the free tier
2026-12-25 · Owner
**Rule:** nothing in this project may cause a charge on AWS. Work that needs more runs on the development machine.

| Consequence | Why |
|---|---|
| Kubernetes runs in kind, not EKS | The EKS control plane costs [$0.10 an hour](https://aws.amazon.com/eks/pricing/), about $73 a month |
| Hosted demo: one small server with containers | A free plan ends [after 6 months or when its credit is used](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier-plans.html), and the account is then suspended |
| Benchmarks and the soak run locally | A small shared server measures AWS's limits, not ours |
| Regions are simulated, until a check on the account shows that two are free | AWS lists several regions as an [advanced feature](https://aws.amazon.com/free/free-tier-faqs/); the free plan may not allow it |

**Cost:** v1 may ship with the words "several regions were tested in simulation only". The specification (§8.5) allows that test, but not a claim of real regional readiness.
**Before anything is created on AWS:** the owner confirms the account's plan, and a budget alarm exists.

### D-015 · Dependencies for tests with real backends
2026-12-25 · Approved with T1
| Module | For | Instead of |
|---|---|---|
| `testcontainers-go` | Real servers in tests. The specification names it | Calling the `docker` command and cleaning up ourselves |
| `go-redis` | Redis and its cluster. The official client | Our own protocol code |
| `pgx` | PostgreSQL. Widely used and maintained | `lib/pq`, which recommends pgx |

The proxy that slows and cuts connections is [Toxiproxy](https://github.com/Shopify/toxiproxy), run as a container and used over its HTTP interface, so it adds no module.

### D-016 · Our own load rig
2026-12-25 · Approved with T1
**Options:** k6; our own.
**Choice:** our own, about 200 lines. It checks every admission against the bound during the run, which k6 cannot do without an extension. k6 stays useful as a second opinion.
**Cost:** we must prove the rig itself: B01, and the test with a server that stops.

### D-017 · The first B01 result was discarded
2026-12-25
**What happened:** three runs at 33,000 requests a second reached the target, but the rig sent requests 21 to 54 ms late at P99. Trials on the same day had been under 1 ms late.
**Cause:** the machine was busy. A thread that only reads the clock lost the processor 212 times in 4 seconds, for up to 12 ms. With the machine calm it lost it 1 to 5 times, and the rig was on time again. The number of workers made no clear difference.
**Choice:** measure again on the calm machine and accept that result. Both results met the target, so nothing was gained by the choice.
**Still open:** the third accepted run was 8.6 ms late. This does not matter for B01, which is a rate. It would for B07, a P99 of 5 ms: that needs a quieter machine.
