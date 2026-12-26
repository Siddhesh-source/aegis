# Threat model

A first version. T4, T5 and T6 test it, and T10 reviews it. **It has not been reviewed by an independent person,** which is needed before high-risk use.

## What is protected

Quotas of each namespace, policies and their history, credentials, and the availability of Seki and Redis. Descriptor values may be personal data.

## Boundaries

```mermaid
flowchart LR
  U["End users: untrusted"] --> S["Calling service: partly trusted"]
  S -->|"TLS, credential"| D["Data plane"]
  O["Operators"] -->|"TLS, role"| C["Control plane"]
  D --> B[("Backends: private")]
  C --> B
```

## Threats

| # | Threat | Answer | Ticket |
|---|---|---|---|
| M1 | One tenant reads or uses up another's quota | Namespace from the credential; checked on every call | T4 |
| M2 | A caller invents an address to escape its limit | Forwarded addresses only from configured proxies | T7 |
| M3 | Endless new keys fill Redis | Budget of new keys, size limits, no eviction | T5 |
| M4 | Large batches or logs block Redis | Caps on items, entries and work per script | T2, T4 |
| M5 | A stolen data credential changes policies | Separate credentials and roles | T6 |
| M6 | An insider weakens a limit | Append-only audit, reason required | T6 |
| M7 | A request or a lease is replayed | TLS; request ID bound to its content; fencing | T3, T8 |
| M8 | Forged load signals lower a limit | Own permission; floor and ceiling | T9 |
| M9 | A flood on Seki itself | Bounded queues, share per namespace, shedding | T5 |
| M10 | Secrets or personal data in logs, metrics, traces | Hashing, redaction, a test that searches for them | T4 |
| M11 | A bad dependency or build step | Pinned actions, scans, SBOM, signatures | T1, T10 |
| M12 | Causing a failure to profit from `open` | `closed` or `strict` for sensitive limits; alarm on degraded decisions | T5 |

## What remains

- A flood of made-up callers uses up the budget of new keys, so real new callers of the same namespace are refused until it refills. Known callers and other namespaces are not affected. Only a limit that every request shares, such as one for the credential, keeps the flood itself small.
- A request with an ID is remembered for a minute. That memory is bounded by the number of requests, not by the budget.
- A node trusts its files. Whoever can write the file of clients can let anybody in.
- `/metrics` has no credential. It shows the names of namespaces and policies, but no callers.
- Someone with full access to Redis can reset limits.
- `open` and `local` let more through during a failure, by design.
- A namespace can still use up its own quota.
