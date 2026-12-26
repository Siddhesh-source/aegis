# Runbooks

One for each alarm in [`alarms.yaml`](../deploy/helm/seki/files/alarms.yaml). First look at the dashboard, then follow the steps. Limits are not lost while you look: failure modes decide, as each policy says.

## error-budget

`SekiErrorBudgetFast`, `SekiErrorBudgetSlow`. Too many decisions are degraded, slower than 50 ms, or did not happen.

1. **Which kind?** `sum by (reason, degraded) (rate(seki_decisions_total[5m]))`.
2. **Degraded or `UNAVAILABLE`:** go to [degraded](#degraded).
3. **`OVERLOADED`:** the nodes have too much to do. Add nodes. If one namespace sends most of it, it can only use its share; ask its owner.
4. **Slow:** compare `seki_backend_seconds` with `seki_decision_seconds`. If the backend is slow, look there. If only the nodes are, look at their CPU: a node at its CPU limit gets slow first.
5. **Since a new version?** Roll back: `helm rollback RELEASE`.

## degraded

`SekiDegraded`. Redis or PostgreSQL does not answer, and failure modes decide. `closed` refuses, `open` allows, `local` counts on each node.

1. **Which backend?** `seki_backend_away` is 1 for it, and the log says why.
2. Is it running, and can the nodes reach it? A network policy or an expired password looks like a failure.
3. **Redis fails over:** wait. Nodes try again after at most 4 seconds. What Redis had not yet copied is forgotten ([`CONSISTENCY.md`](CONSISTENCY.md)).
4. **PostgreSQL has no standby:** strict limits refuse, because a commit on one server could be lost. Bring a standby back. Do not turn off `synchronous_standby_names`.
5. If callers are hurt more than the limit protects, change `on_failure` of that policy.

## excess

`SekiTooManyAdmitted`. The probe got more out of a limit than it allows. This must not happen without a failure.

1. **Did Redis fail over, restart or lose data?** `INFO server` shows its age. That explains one excess ([`CONSISTENCY.md`](CONSISTENCY.md)).
2. **Is its `maxmemory-policy` still `noeviction`?**
3. **Do all nodes have the same key secret and the same Redis?** Two different ones count apart.
4. **Does the policy of the probe still have the limit that the probe expects?**
5. None of these: it is a defect. Keep the logs, set limits that must hold to `strict`, and open an issue.

`SekiProbeSilent`: the probe does not run, or gets no complete round. Its log says why.

## policies

`SekiPoliciesDiffer`. Some nodes have kept older policies for more than a minute.

1. `sekictl -namespace NAME status` lists the nodes that are behind, and why.
2. **The node does not reach PostgreSQL:** see its log. It goes on with its last policies.
3. **It refuses the new ones:** it is an older version of Seki, or lacks a backend that they need. Roll the policies back, or bring the node up to date.
4. **The store has lost changes:** after a restore from a backup, see [Operations](OPERATIONS.md#5-backup-and-recovery).

## rollback

`SekiRefusalsJumped`. Many more requests are refused since policies changed.

1. `sekictl -namespace NAME audit` shows who changed what, and why.
2. If it was not meant: `sekictl -namespace NAME -version LAST_GOOD -reason "too many refusals" rollback`. All nodes have it within 5 seconds.
3. Try the change again as a shadow (`-shadow`) and look at `seki_shadow_decisions_total` first.

## memory

`SekiRedisFull`. At 100% no new limit can start: those requests follow their failure mode. Redis evicts nothing.

1. `sum by (namespace) (rate(seki_new_keys_total[5m]))` shows who starts limits. A policy for a descriptor that callers can invent, such as an address, starts one for each value.
2. **An attack:** lower `new_keys` for that namespace. Limits that exist go on.
3. **Growth:** give Redis more memory, or go to a cluster. Shorter windows need less, and `sliding_window_log` needs the most.

## leases

`SekiBudgetsLost`. Nodes or regions get budgets and lose them: neither spent nor given back.

1. **Do nodes stop without notice?** Each takes its budgets with it. Look for restarts and for `OOMKilled`.
2. **`kind="region"`:** the coordinator cannot be reached for more than a minute. See [degraded](#degraded).
3. Limits that refill recover by themselves. In a window, the lost part stays used until the window ends.
