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
