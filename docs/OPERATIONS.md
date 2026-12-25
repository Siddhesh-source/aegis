# Operations

The plan for running Aegis. A runbook counts only after it has been practised (T10).

## 1. Ways to run it

| Profile | Nodes | Backends | For |
|---|---|---|---|
| `dev` | 1 | One Redis, one PostgreSQL, by Docker Compose | Trying it |
| `standard` | 3 or more | Redis with failover, PostgreSQL | One region |
| `cluster` | 3 or more | Redis Cluster, PostgreSQL | Many keys |
| `regional` | 3 or more in each region | Redis in each, one coordinator | Several regions |

Kubernetes and Helm cover all but `dev`. A simulated second region on one machine does **not** prove a regional deployment.

**On AWS, everything stays within the free tier** ([D-014](DECISIONS.md)): a hosted demo is the `dev` profile on one small server. The other profiles run locally, with Kubernetes in kind.

**Redis Cluster needs TLS between its nodes** (`tls-cluster yes`). Redis 8.12 refuses to start a cluster without it, unless its protection is turned off. Only our tests turn it off.

## 2. Service targets

| Target | Counts as good | Period |
|---|---|---|
| 99.99% available | A correct decision within 50 ms. **A degraded decision is not good,** even if it allowed the request | 30 days |
| 99% under 5 ms | Seen by the caller, same region | 30 days |
| Policies equal within 5 s | All ready nodes on the active version | Each change |

99.99% leaves 4 minutes 19 seconds in 30 days. Alarms look at how fast that is used up, over a short and a long window.

## 3. Signals

| Metric | Labels |
|---|---|
| `aegis_decisions_total` | namespace, policy, outcome, reason, degraded |
| `aegis_decision_seconds` | interface, outcome |
| `aegis_backend_seconds`, `aegis_backend_errors_total` | backend, operation |
| `aegis_breaker_state`, `aegis_pool_waiting`, `aegis_queue_depth` | backend |
| `aegis_new_keys_total` | namespace |
| `aegis_policy_version`, `aegis_policy_age_seconds` | namespace |
| `aegis_leases`, `aegis_lease_wasted_tokens_total` | kind |
| `aegis_adaptive_limit`, `aegis_region_budget` | policy, region |

**Never a label:** user, address, key, request ID. The hottest keys are available as hashes from a protected call, in a list of fixed size.

Logs are JSON with a correlation ID. Traces keep a sample, all errors and all slow decisions.

## 4. Alarms and runbooks

| Alarm | Severity | Runbook, written in T10 |
|---|---|---|
| Error budget used too fast | Page | Which part is slow or failing |
| Degraded decisions | Page | Backend loss |
| More admitted than the bound | Page | Wrong enforcement |
| Policy versions differ for 1 minute | Ticket | Policy distribution |
| Memory of Redis above 75% | Ticket | Capacity and new keys |
| Refusals jump after a policy change | Page | Rollback |
| Lease or region budget stuck | Ticket | Leases and regions |

## 5. Backup and recovery

| Data | Backup | Loss at most | Back within |
|---|---|---|---|
| Policies, roles, audit | Continuous archive and daily copy, kept 30 days | 5 minutes | 30 minutes |
| Strict quotas | Synchronous standby, and the same archive | 0 in a failover | 30 minutes |
| Redis counters | None | All | Start empty |

**Old counters are not restored.** A copy from yesterday would grant quota already used. After restoring *strict* quotas from an archive, the affected windows stay closed until they end, or an operator releases them, and the audit log records it.

## 6. Upgrades

One node at a time. A new version reads the state and the policies of the version before. A changed state format gets a new key prefix, and the release notes state the one-time effect on limits. Database changes only add until the older version is gone.
