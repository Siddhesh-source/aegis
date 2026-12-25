# Distributed Rate Limiter — V1 Production Engineering Specification

## 1. Objective and release contract

Build an independently deployable, general-purpose, production-oriented distributed rate-limiting infrastructure service in Go. It must deliver predictable enforcement under concurrency, uneven traffic, configuration changes, overload, dependency failures and regional outages, with documented correctness, latency, availability and resource guarantees.

**All requirements in this document are mandatory for V1.** Previously designated P0, P1 and P2 features are all release-blocking. Milestones are implementation sequencing, not permission to defer scope. No placeholders, mock-only integrations, undocumented limitations, disabled-by-default unfinished features or unsupported production claims qualify as completion. Optional deployment profiles and explicitly documented algorithm/consistency choices are permitted; their implementations and tests are mandatory.

Before implementation, inspect the existing repository, architecture, conventions, tests, CI and documentation. Preserve established conventions where compatible with this specification. Record gaps and architectural decisions. Do not rewrite working components without justification. Maintain a requirement-to-code-to-test traceability matrix and evidence of completion. Do not claim certification or production readiness merely from feature completion.

## 2. Architecture

- Go decision service with horizontally scalable replicas and independently manageable control plane and data plane. Start with cohesive modules; justify any process or service boundary with measurable operational needs.
- HTTP/REST and gRPC interfaces behind an appropriate load balancer; support direct SDK and gateway integration.
- Redis standalone, highly available Redis and Redis Cluster deployment profiles; shared atomic enforcement state, bounded connection pools and key lifecycle management.
- Durable policy store (PostgreSQL is the reference choice), versioned policy distribution and local last-known-good policy snapshots. No management database query on the decision hot path.
- Local in-memory enforcement, hybrid local/global enforcement, distributed quota leasing and multi-region enforcement.
- Pluggable storage contract with at least Redis and a second real backend with documented consistency semantics (e.g. transactional PostgreSQL); in-memory backend for local enforcement and testing. Verify each backend's supported capabilities and reject unsupported policy combinations explicitly.
- Cross-cutting authentication, authorization, observability, health checks, configuration, deployment and recovery.
- Publish architecture diagrams, request sequence diagrams, state models, failure modes, threat model and architectural decision records.

## 3. Algorithms

| Algorithm | Required semantics |
|---|---|
| Fixed window | Atomic bounded counter; documented boundary bursts and reset alignment. |
| Token bucket | Configurable capacity, refill rate, weighted cost and burst allowance. |
| Sliding window counter | Bounded memory; documented approximation and error characteristics. |
| Sliding window log | Exact rolling-window accounting under healthy authoritative state; bounded retention and resource controls. |
| Leaky bucket | Explicit policing or shaping semantics; if shaping, bounded queues, cancellation and maximum wait. |
| GCRA | Document theoretical arrival time, burst tolerance and weighted requests. |

For every algorithm, define mathematical model, time and memory complexity, time source, boundary behavior, weighted cost, retry-after calculation, state expiry, precision and overflow limits, concurrent correctness, storage compatibility and migration semantics. Implement deterministic reference-model tests and randomized invariant tests. Never describe an approximate algorithm as exact. Use integer/fixed-point arithmetic where appropriate. Handle clock rollback and skew explicitly.

## 4. Policy engine

Support limits by user, IP, tenant, API key, endpoint, global scope and arbitrary validated descriptors. Support composite keys, hierarchical quotas, multiple simultaneous time windows, weighted costs, configurable bursts, authorized exemptions, priority classes and fair-share allocation. Specify key canonicalization, namespace isolation, IPv4/IPv6 handling, trusted proxy boundaries and identity provenance.

Policies must be declarative, validated, versioned and independently configurable. Define matching precedence, conflict resolution, defaults, missing descriptors, unknown policies, maximum descriptor count/depth, maximum cost and policy count. A request subject to multiple hard quotas must be denied if any hard quota is exhausted. Define whether rejected decisions consume quota from other policies; implement all-or-nothing accounting where promised, and reject unsupported cross-shard atomic combinations rather than falsely claiming atomicity. Document how policy changes affect existing counters, leases and in-flight requests.

Support dry-run/shadow evaluation without modifying enforced quota state; separately account for hypothetical decisions. Support deterministic canary rollout, rollback and per-policy failure behavior. Provide policy simulation and validation before activation.

## 5. Distributed correctness

- Atomic check-and-consume; no unsafe read-modify-write. Use bounded Redis Lua scripts or Redis Functions where suitable; support script reload and cluster routing. Handle hash-slot restrictions explicitly.
- Shared logical quotas across replicas: adding replicas must not multiply the global limit.
- Establish authoritative time semantics, handle skew, boundary conditions and backward clock movement.
- Define retry behavior for ambiguous outcomes, including timeouts after successful consumption. Support bounded idempotency/deduplication where the API promises it; specify retention, scope and cost mismatch behavior. Do not blindly retry mutating calls.
- Expire idle keys safely without resetting live quotas early. Protect against overflow, negative costs, precision errors and duplicate operations.
- Document exact versus approximate enforcement, healthy-state guarantees, maximum overshoot/under-admission where bounded, and behavior during failover, partition, eviction and state loss. Redis atomicity is not strong consistency across failovers; asynchronous replication can lose acknowledged writes.
- Define consistency profiles and explicitly reject configurations that require guarantees the selected backend cannot provide. A strict profile must use an authoritative coordination/storage design that actually meets its stated guarantees, and sacrifice availability when necessary.
- Validate configuration convergence, monotonic versioning and safe rollout across replicas. Do not promise instantaneous global configuration changes unless implemented and verified.

## 6. Resilience and failure policies

| Failure | Required response |
|---|---|
| Decision replica crash | Healthy replicas continue; readiness and load balancing remove failed instance. |
| Redis/backend unavailable | Per-policy fail-open, fail-closed or conservative local fallback. |
| Slow backend | Bounded deadlines, cancellation, circuit breaker and controlled retry policy. |
| Network partition | Explicit consistency/availability behavior; strict quotas cannot silently become independent local quotas. |
| Policy store unavailable | Continue with validated last-known-good configuration according to staleness policy. |
| Overload | Bounded concurrency, bounded queues, load shedding and backpressure. |
| Pool exhaustion | Bounded wait, cancellation and explicit errors. |
| Invalid policy | Reject without disrupting active configuration. |
| Restart/deployment | Graceful shutdown, readiness transition, connection draining. |
| Backend failover | Recovery, state-loss detection where feasible, documented quota impact. |
| Regional outage | Defined failover, lease fencing, quota guarantees and recovery procedure. |

Implement all three failure modes per policy. Fail-open permits traffic but records degraded decisions; fail-closed denies or reports dependency unavailability according to integration contract; local fallback supplies bounded partial protection and must not be represented as exact global enforcement. Distinguish quota rejection from service failure. Include jittered bounded retries only where safe, circuit recovery, fallback transition telemetry, cold-start behavior, resource limits and dependency isolation. Define eviction policy and handling of lost state. No unbounded goroutines, queues, retries or connection creation.

## 7. Control plane

Implement policy CRUD, schema validation, authenticated administration, RBAC, audit history, versioned immutable snapshots, optimistic concurrency, dynamic updates without restart, atomic local activation, rollback, propagation status and stale-config detection. Support canary rollout and shadow policies. Define bootstrap behavior, snapshot persistence, configuration compatibility across versions, update/delete semantics and recovery after missed notifications. Expose API and practical CLI or administrative interface; a polished custom UI is not a prerequisite, but all management and operational capabilities are mandatory.

## 8. Advanced distributed capabilities (all mandatory)

### 8.1 Hot-key mitigation and hybrid enforcement
Detect skew and hot keys; implement safe mitigation with bounded local caches, local prefilters or quota leasing as appropriate. Measure the trade-off between backend load, quota accuracy, latency and fairness. Never shard a hard quota into independent counters without an explicit allocation or coordination strategy.

### 8.2 Batch decisions
Provide bounded batch APIs with per-item results, documented atomicity, partial failure, duplicate handling, size limits and cancellation. Benchmark network round-trip savings.

### 8.3 Concurrent request limiting
Implement acquire/release for in-flight work with unique lease identities, expiry, renewal where supported, idempotent release, crash recovery and fencing where needed. Define long-running request behavior and distinction between rate and concurrency limits.

### 8.4 Distributed quota leasing
Allocate bounded token budgets to replicas or regions from an authoritative coordinator. Implement lease identity, version, expiry, renewal, safe reclamation, fencing, duplicate-grant prevention, crash recovery, stranded capacity handling and allocation fairness. Prevent stale leases from being reused after recovery. Document safety assumptions (including clocks and enforcement at expiry), overshoot bounds and utilization loss. Validate against partitions and concurrent reallocation.

### 8.5 Multi-region rate limiting
Implement and test a genuine multi-region-capable deployment. Offer explicit strict coordinated and bounded regional allocation profiles; quantify latency, availability, quota utilization and overshoot trade-offs. Define regional routing, partition behavior, coordinator failover, lease expiry, reconciliation, policy propagation, regional clock skew and recovery. A local simulated multi-region test topology is useful but does not replace documented validation in independent failure domains before claiming real multi-region production readiness.

### 8.6 Adaptive rate limiting
Adjust effective limits using measurable downstream saturation signals (latency, errors, concurrency or resource utilization). Implement bounded adjustment, smoothing, cooldown, hysteresis, stale-signal handling, safe defaults, manual override and rollback. Preserve hard quota ceilings and priority guarantees. Test stability under oscillating load and demonstrate benefit against a static baseline.

### 8.7 Priority and fair-share allocation
Implement configurable traffic classes, reserved capacity and weighted fair allocation across tenants. Define borrowing of unused capacity, starvation bounds or explicit starvation policy, overload behavior and interaction with global caps. Benchmark noisy-neighbor isolation and fairness under skewed demand.

## 9. APIs and SDKs

Mandatory interfaces: REST with OpenAPI specification; gRPC with versioned protobuf contracts; batch decision APIs; control-plane APIs; Envoy Rate Limit Service (RLS) compatibility; Kubernetes integration; Go HTTP middleware (and gRPC integration where appropriate).

Mandatory SDKs: Go, Java, Python and TypeScript. Each must include typed requests/responses, connection reuse, deadlines/cancellation where applicable, secure authentication, safe retry semantics, error mapping, failure policy integration, examples, package/release automation, compatibility tests and documented installation. Provide integration examples against independently deployed services. Do not publish nonfunctional SDK stubs.

Example decision response:

```json
{
  "allowed": false,
  "limit": 100,
  "remaining": 0,
  "retry_after_ms": 2400,
  "policy_id": "login-limit",
  "policy_version": 12,
  "reason": "QUOTA_EXCEEDED",
  "degraded": false
}
```

For multiple quotas, return per-policy results and define aggregate remaining/retry semantics. Distinguish invalid requests, unauthorized requests, quota exhaustion, dependency failure and internal errors. The enforcement middleware returns HTTP 429 for actual quota rejection and Retry-After when meaningful (HTTP delay-seconds or HTTP-date, not raw milliseconds); the decision API may return a successful decision containing a denial. Use appropriate gRPC status and Envoy protocol semantics. Treat optional rate-limit headers according to their documented specification/version, not as universally finalized standards. Provide API versioning, compatibility policy, request-size and batch-size bounds, correlation IDs and integration guides.

## 10. Security

- TLS for network connections; support mTLS, authenticated service clients and secure credential rotation. Authenticate callers and authorize quota namespaces, policy IDs and operations. Separate administrative and data-plane permissions.
- Tenant isolation and least-privilege backend credentials. Validate authorization on every relevant operation; tenant identifiers supplied by clients are not proof of identity.
- Administrative RBAC, audited policy changes, sensitive-data redaction and restricted metrics/debug endpoints.
- Validate input types, cost, key length, descriptor depth, policy parameters and payload size. Protect against cardinality abuse, uncontrolled key creation, memory exhaustion and expensive scripts/batches. Use bounded resource budgets and safe eviction/state-loss semantics.
- Trust forwarded IP headers only from configured trusted proxies; canonicalize keys and avoid unnecessary storage of sensitive identifiers.
- Secure secrets handling, non-root runtime, hardened containers, dependency scanning, static analysis, SBOM, signed artifacts and vulnerability response process.
- Threat model covering untrusted clients, compromised tenants, unauthorized configuration, quota manipulation, replay, denial of service and supply-chain risk. Test isolation, authentication, authorization and resource exhaustion. Document residual risks; obtain independent review before high-risk production use.

## 11. Performance and scalability

Initial engineering targets (not universal standards; validate on declared hardware and topology): sustained 10,000+ decisions/s per instance, healthy same-region end-to-end P99 decision latency below 5 ms, 99.99% decision availability objective and zero normal-operation quota overshoot for exact hard-quota algorithms under their stated healthy-state assumptions. Define separate targets for strict multi-region, batch, fallback and control plane. Set measurement windows, workload, valid request population, deadline and error budget. A degraded allow is not automatically a correct decision for SLO purposes. Do not weaken correctness to meet latency targets.

Optimize using evidence: bounded goroutines, context cancellation, efficient serialization, connection pooling, low allocation hot paths, minimal lock contention, bounded caches and profiling with pprof. Compare local, Redis, leased, batch and multi-region modes. Measure uniform and highly skewed workloads, mixed policies, weighted costs, realistic key cardinality, allowed and denied traffic, cold/warm state and saturation.

Publish P50/P95/P99/P99.9 latency; sustained and peak throughput; CPU; memory per active key; backend operations per decision; allocations/op; quota accuracy; scaling efficiency; recovery time; cost per million decisions; errors and fallback rate. Include hardware, versions, network topology, replica/backend count, request distributions, algorithm, test duration, concurrency, offered versus achieved load, raw results and reproducible commands. Avoid coordinated omission in latency tests. Identify bottlenecks and publish baseline versus optimized results; never extrapolate in-memory microbenchmarks into distributed production claims.

## 12. Observability and operational objectives

Implement Prometheus metrics, Grafana dashboards, OpenTelemetry tracing, structured JSON logging, liveness/readiness/startup checks, SLO/error-budget monitoring and actionable alerts.

Measure decision counts by bounded outcome/reason labels, latency histograms, errors, fallback mode, quota overshoot (where measurable), backend latency/errors, pool saturation, queue depth, key cardinality estimates, hot-key indicators, active replicas, policy version/propagation lag, lease utilization/expiry, regional health, adaptive limit changes, fairness and runtime CPU/memory/GC/goroutines. Keep raw user IDs, IPs, arbitrary keys and other high-cardinality values out of metric labels. Sample traces appropriately and redact secrets. Provide dashboards for service health, enforcement, backend health, configuration, regional/lease behavior, and capacity planning. Alerts need severity, thresholds, runbook links and tested delivery. Distinguish liveness from dependency readiness and intentional degraded operation.

## 13. Testing and acceptance

Mandatory test suites:

| Category | Scope |
|---|---|
| Unit | Algorithms, policy matching, time, numeric boundaries, configuration. |
| Property-based/model-based | Randomized sequences checked against reference models and invariants. |
| Fuzz | API, descriptors, parsing, costs, policy input and state transitions. |
| Race/concurrency | Go race detector, contention, concurrent updates and cancellation. |
| Integration | Real Redis, Redis Cluster, alternative backend and durable policy store using reproducible containers. |
| Contract | REST/OpenAPI, gRPC, Envoy RLS and all four SDKs. |
| Distributed | Multi-replica shared quotas, retries, policy convergence and cluster topology. |
| Performance | Benchmarks, load, stress, spike and soak tests with regression gates. |
| Chaos | Backend crashes, slowdowns, network partitions, clock skew, replica loss, regional outage and failover. |
| Security | AuthN/AuthZ, tenant isolation, malicious inputs, cardinality and exhaustion. |
| Deployment | Kubernetes/Helm installation, upgrades, rollback, autoscaling and rolling releases. |
| Advanced features | Leasing, fairness, adaptive stability, concurrency leases, shadow and canary. |
| Recovery | Policy restore, backend recovery, state-loss behavior and disaster recovery. |

Use Go testing, fuzzing, `go test -race`, Testcontainers, k6 or equivalent, Toxiproxy and pprof. CI must run reproducible required checks; long-running and infrastructure-intensive suites may use scheduled/release workflows but must pass for the release candidate. Avoid flaky tests with fake clocks and deterministic seeds where appropriate.

### Minimum release acceptance scenarios

| Scenario | Expected result |
|---|---|
| 1,000 concurrent unit-cost requests against fresh fixed quota 100 in one window | Exactly 100 admitted with healthy authoritative state, no boundary crossing or retries. |
| Multiple replicas and horizontal scale-out | Global quota does not multiply. |
| Ambiguous timeout after commit | Documented deduplication or bounded retry/accounting behavior. |
| Redis cluster cross-slot policy | Correct supported execution or explicit validation rejection. |
| Backend disconnect/slowdown | Configured fallback and bounded response time; correct degraded telemetry. |
| Primary failover | Recovery with measured/documented state-loss and quota impact. |
| Policy update under load | No partial local config; version convergence within declared objective. |
| Replica termination | Remaining replicas continue; safe lease recovery. |
| 10x design offered load | Controlled degradation, bounded resource use and recovery. |
| Millions of unique keys | Memory/cardinality limits enforced without silent violation of hard quotas. |
| 24-hour soak | No unbounded memory, connection or goroutine growth; stable latency. |
| Concurrent lease acquisition/reclamation and regional partition | No violation beyond declared consistency bound; no duplicate lease use. |
| Clock skew/rollback | Defined safe behavior; no undocumented quota creation. |
| Mixed high/low priority and noisy tenants | Measured isolation and documented fairness. |
| Adaptive oscillating workload | Stable bounded response, safe fallback and preserved hard caps. |
| Shadow/canary rollout | No unintended enforcement; deterministic cohort and rollback. |
| Kubernetes scaling/rolling update | Defined availability and quota guarantees maintained. |
| All four SDKs and Envoy integration | End-to-end contract and error behavior verified. |
| Backup/restore and regional recovery | Declared recovery objectives validated; no false guarantees about restored transient counters. |

## 14. Deployment, CI/CD and release engineering

All mandatory: multi-stage reproducible Docker builds; non-root containers; environment/file-based configuration and secret injection; graceful shutdown; health probes; CPU/memory limits; versioned APIs; semantic versioning; reproducible releases; automated CI/CD; multi-architecture images (amd64/arm64); SBOM; signed images/release artifacts; dependency and vulnerability scans.

Kubernetes deliverables: manifests and Helm chart, services, deployments, configuration/secrets integration, startup/readiness/liveness probes, resource requests/limits, HPA with justified metrics, pod disruption budgets, topology spread/anti-affinity, rolling updates, network policies, least-privilege service accounts, secure defaults, Redis/backend connectivity, control-plane deployment and multi-region deployment examples. Provide local Docker Compose and local Kubernetes quickstarts, plus production-oriented deployment profiles. Validate upgrades, rollback, autoscaling, node disruption and failure recovery. Do not assume Kubernetes alone guarantees high availability or correctness.

CI/CD gates: formatting, lint, vet, static/security analysis, unit/property tests, race detection, integration and contract tests, build/package all SDKs, image build/scan, SBOM/signing, Helm lint/render/install tests, performance regression checks and release-candidate chaos/soak evidence. Require review and traceable release provenance; no secrets in source, logs or images. Define deployment promotion, migration compatibility, rollback and version support.

Backup durable policies, configuration, audit records and relevant backend state according to stated semantics. Document RPO/RTO, backup retention, restoration and disaster recovery. Restoring old rate-limit counters may violate quotas: define safe recovery, fencing or conservative admission behavior. Test recovery instead of merely creating backups.

## 15. Documentation and developer experience

Publish README, quickstart, API specs, SDK guides for all four languages, Envoy and Kubernetes examples, policy reference, algorithm guarantees, consistency/failure matrix, configuration reference, deployment/upgrade/rollback instructions, architecture decisions, threat model, performance reports, incident runbooks, recovery procedures, troubleshooting, contribution guidelines and release notes. Include sample applications demonstrating user/tenant/endpoint/global quotas and failure behavior. Provide reproducible commands and examples; avoid undocumented magic defaults.

## 16. Implementation milestones (all part of V1)

1. Repository audit, requirements traceability, architecture, threat model, correctness contracts and baseline test harness.
2. Algorithms, policy engine, atomic Redis enforcement, storage abstraction, second backend and distributed correctness.
3. Resilience, local fallback, control plane, dynamic configuration, security and observability.
4. REST/gRPC, batch API, Go/Java/Python/TypeScript SDKs, middleware and Envoy compatibility.
5. Hot-key mitigation, hybrid enforcement, concurrency limits, quota leasing, multi-region, adaptive limits, priority/fairness and shadow/canary rollout.
6. Docker, Kubernetes, Helm, HPA, CI/CD, multi-architecture signed releases, SBOM, backup/recovery and operational documentation.
7. Comprehensive acceptance testing, profiling, benchmark publication, fault injection, security review, defect remediation and release audit.

Milestones may overlap. No milestone is a standalone V1 release unless all requirements are satisfied. Track dependencies and risks rather than skipping difficult features.

## 17. V1 release gate

- [ ] All six algorithms implemented, documented and validated.
- [ ] Generic hierarchical, weighted, composite and multi-window policies.
- [ ] Distributed correctness, bounded state, explicit clock/retry/consistency semantics.
- [ ] Redis deployment profiles and real alternative storage backend.
- [ ] All three failure modes, overload control and recovery.
- [ ] Versioned control plane, rollback, shadow and canary policies.
- [ ] REST/gRPC/batch APIs, Envoy integration, Go middleware and four SDKs.
- [ ] Hot-key mitigation, hybrid enforcement and distributed quota leasing.
- [ ] Concurrent request limiting, multi-region, adaptive limiting, priority and fair-share allocation.
- [ ] Authentication, TLS/mTLS support, RBAC, tenant isolation and security controls.
- [ ] Metrics, traces, logs, dashboards, health checks, SLOs and alerts.
- [ ] Reproducible performance reports and verified correctness/failure bounds.
- [ ] All mandatory test suites and acceptance scenarios pass.
- [ ] Docker, Kubernetes, Helm, HPA, rolling deployments and operational controls.
- [ ] CI/CD, multi-architecture builds, SBOM, signed artifacts and release provenance.
- [ ] Backup/restore, disaster recovery, runbooks and documentation validated.
- [ ] Traceability matrix links every requirement to implementation, tests and evidence.
- [ ] No unresolved release-blocking correctness/security issues; residual risks documented.

If any mandatory item is incomplete, V1 is incomplete. Report blockers explicitly; do not silently downgrade or defer requirements. Proposed performance targets must be demonstrated on stated deployment profiles or formally revised with owner approval and evidence. Production readiness remains workload- and environment-specific and requires operational validation, not just a checklist.

## 18. Engineering references

Use these as reference implementations/specifications, not as claims of certification or a requirement to copy their designs:

- Envoy Go rate-limit service: https://github.com/envoyproxy/ratelimit
- Envoy rate limiting architecture: https://www.envoyproxy.io/docs/envoy/latest/intro/arch_overview/other_features/global_rate_limiting
- Uber Go rate limiter: https://github.com/uber-go/ratelimit
- Redis Cell (GCRA): https://github.com/brandur/redis-cell
- Kong Gateway: https://github.com/Kong/kong
- Cloudflare Pingora: https://github.com/cloudflare/pingora
- Redis replication: https://redis.io/docs/latest/operate/oss_and_stack/management/replication/
- Redis WAIT: https://redis.io/docs/latest/commands/wait/
- Redis Cluster specification: https://redis.io/docs/latest/operate/oss_and_stack/reference/cluster-spec/
- HTTP 429: https://www.rfc-editor.org/rfc/rfc6585
- HTTP semantics / Retry-After: https://www.rfc-editor.org/rfc/rfc9110
- IETF RateLimit header work: https://datatracker.ietf.org/doc/draft-ietf-httpapi-ratelimit-headers/
- Go diagnostics: https://go.dev/doc/diagnostics
- Kubernetes documentation: https://kubernetes.io/docs/
- OpenTelemetry: https://opentelemetry.io/docs/
- Prometheus: https://prometheus.io/docs/

## 19. Scope assumptions and engineering priorities

This specification assumes a general-purpose Go service, Redis as the reference distributed backend and PostgreSQL as a suggested durable policy store. It does not assume any existing repository implementation has been verified. The second storage backend, strict consistency profile, CLI/management interface and concrete SDK acceptance criteria are explicit engineering choices to make previously broad requirements testable. Equivalent technologies may be selected through documented architectural decisions without removing capabilities.

Suggested engineering attention allocation: correctness 25%, reliability 20%, performance 20%, policy engine 10%, security 10%, testing 5%, observability 5%, developer experience 5%. These are planning weights, not permission to reduce testing or any mandatory requirement. Avoid unjustified microservices, Kafka, AI features or dashboard work at the expense of correctness. Kubernetes is mandatory but does not need to precede core correctness work. A polished custom management UI is not imposed beyond functional management interfaces and operational dashboards.

The initial performance numbers are proposed targets, not verified benchmarks. Reference links are provided for further engineering verification; this specification is not an external audit. Full V1 is a substantial infrastructure engineering undertaking; do not confuse feature coverage with proven reliability.
