# Internal packages

Each appears in the ticket that needs it. Names may change; the borders should not.

| Package | Holds | Ticket |
|---|---|---|
| `bound` | Finds a stretch of time above a bound | T1 |
| `load` | Sends on a schedule and reports what came back | T1 |
| `testenv` | Real backends for tests, and ways to break them | T1 |
| `algorithm` | Models, scripts and numbers of the six algorithms; `replay` compares them | T2 |
| `evidence` | Writes the results that `repocheck` reads | T2 |
| `rig` | Runs nodes as programs, for the benchmarks | T5 |
| `policy` | Descriptors, matching, validation, keys | T3 |
| `decision` | Finds the limits of a request, and counts on all or none | T3 |
| `storage` | The contract of a backend, and its implementations | T3 |
| `service` | REST, gRPC, batches, credentials, shedding | T4 |
| `resilience` | Gate before a backend, local counting, budget of new keys | T5 |
| `control` | Versions, snapshots, roles, audit, the API for operators | T6 |
| `envoy` | Rate limit service protocol | T7 |
| `lease` | Budgets and work in progress, with fencing | T8 |
| `region`, `adaptive`, `fairness` | As named | T9 |
