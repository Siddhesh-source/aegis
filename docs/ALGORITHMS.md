# Algorithms

What each algorithm promises, and at what cost. Implemented in T2. Until then this is a contract, not a description of code.

## 1. Rules for all six

- **Time** is the clock of the storage backend: `TIME` in Redis, `clock_timestamp()` in PostgreSQL. A node's clock never enters a shared decision.
- **Units** are whole microseconds and whole tokens, or millionths of a token. No floating point in stored state.
- **A clock that goes back:** every state keeps the latest time it has seen, and uses that if the clock shows less. Callers may wait longer. Nobody gains quota.
- **A clock that jumps forward** gives quota early, once, by the size of the jump. A failover to a server with another clock does the same.
- **Numbers:** values in Redis scripts are doubles, exact up to 2^53. A policy whose largest intermediate value could pass that is refused when saved.
- **Cost** is a whole number from 1 to the capacity of the limit. Zero, negative and larger costs are invalid requests, not refusals.
- **Expiry:** state expires only when it equals no state at all, plus one second.
- **A refusal changes nothing** in the state of the limit.
- **Changing algorithm** starts new state under a new key. Changing only the numbers keeps the state where the table below says so.

`L` is the limit, `W` the window, `r` the rate per second, `b` the burst, `c` the cost, `T` any stretch of time.

| Algorithm | Exact? | Most admitted in any stretch | State | Time | New numbers keep the state |
|---|---|---|---|---|---|
| Fixed window | Exact per window | Up to `2L` in a stretch of `W` across an edge | One counter | O(1) | Yes, if `W` is the same |
| Token bucket | Exact | `b + r × T` | Tokens, time | O(1) | Yes, capped at the new burst |
| Sliding window counter | **Approximate** | Almost `2L` in the worst case; usually close to `L` | Two counters | O(1) | Yes, if `W` is the same |
| Sliding window log | Exact | `L` in every stretch of `W` | One entry per admitted request | O(log n), plus removals | Yes |
| Leaky bucket | Exact | `b + r × T` | Level, time | O(1) | Yes, capped |
| GCRA | Exact | `b + r × T` | One time | O(1) | Yes |

"Exact" always means: while the backend keeps its data ([`CONSISTENCY.md`](CONSISTENCY.md)).

## 2. Fixed window

`window = floor(now / W)`, aligned to the Unix epoch or, for days and months, to a stated time zone. State is one hash with the window and its count. Allowed if `count + c <= L`. Retry after the window ends.

**Weakness:** `L` at the end of one window and `L` at the start of the next.

## 3. Token bucket

```text
refill  = elapsed × r                 -- in millionths of a token, rounded down
tokens  = min(b, tokens + refill)     -- the remainder of the rounding is kept
allowed = tokens >= c
retry   = ceil((c - tokens) / r)
```

## 4. Sliding window counter

```text
estimate = previous × (W - elapsed in this window) / W + current
allowed  = estimate + c <= L          -- estimate rounded up
```

It assumes that the requests of the previous window were spread evenly.

- **Worst case.** `L` requests arrive at the very end of a window. Near the end of the next one, almost `L` more are allowed. Both fall into one stretch of `W`, so almost `2L` pass. **It must not be used for a hard limit.**
- **In practice.** Cloudflare compared 400 million requests from 270,000 sources and found 0.003% wrongly allowed or limited ([2017](https://blog.cloudflare.com/counting-things-a-lot-of-different-things/)). That is their traffic, not ours; T2 measures even, bursty and hostile traffic.

## 5. Sliding window log

A sorted set holds each admitted request, scored by time. Old entries are dropped, then costs are added up. Retry when enough old cost has left the window.

Its memory grows with `L`. So `L` is capped (10,000 entries per key at first), and a larger limit is refused with a hint to use another algorithm. Entries are removed in bounded steps, so one call cannot block Redis for long.

## 6. Leaky bucket

Aegis uses it for **policing:** a request that would overflow the bucket is refused, never queued.

```text
level   = max(0, level - elapsed × r)
allowed = level + c <= b
```

**Honest note:** as a meter, this is the token bucket seen from the other side, and it admits the same requests. It exists for teams that think in levels. Shaping, which delays requests, would need a queue in Aegis for other people's traffic, so it is not offered.

## 7. GCRA

One number, the **theoretical arrival time** (TAT): when the caller would be back to a full burst.

```text
interval  = ceil(period / count)      -- rounded up, so the rate is never above the stated one
tolerance = interval × b
new       = max(TAT, now) + interval × c
allowed   = new - now <= tolerance
retry     = new - tolerance - now
```

1 request a second, burst 3:

| Request at | TAT before | New TAT | Ahead of now | Answer |
|---|---|---|---|---|
| 0.0 s | none | 1.0 | 1.0 | Allowed, 2 left |
| 0.0 s | 1.0 | 2.0 | 2.0 | Allowed, 1 left |
| 0.0 s | 2.0 | 3.0 | 3.0 | Allowed, 0 left |
| 0.5 s | 3.0 | 4.0 | 3.5 | **Refused,** wait 0.5 s |
| 1.0 s | 3.0 | 4.0 | 3.0 | Allowed, 0 left |

## 8. Giving back

A check may touch limits in different partitions of a Redis Cluster, where no single script can decide. If the policy allows it (`accounting: compensated`), Aegis counts on each, then gives back when one refuses.

Subtracting the cost **is wrong** for limits that refill. One request a second: A counts at 0.0 (TAT 1.0), B at 0.9 (TAT 2.0). Giving A back sets 1.0. Without A, B alone would have left 1.9. The caller gained 0.9 s and can exceed the limit. The safe rule returns only what time has not already repaid:

```text
refund = max(0, interval × c - (now - time of counting))
```

| Algorithm | Giving back |
|---|---|
| GCRA, token bucket, leaky bucket | The rule above, in their own units |
| Fixed window, sliding counter | Subtract from the window it was counted in, if that window is still stored |
| Sliding log | Remove the entry by its ID |

It happens at most once per request ID. Until then others may be refused needlessly. If it is lost, quota is wasted. Neither admits too many.

## 9. Proof

Each algorithm has a plain Go model, written for clarity. T2 is done when script and model agree on 1,000,000 random steps per algorithm, including weights, rollbacks of the clock and changes of the numbers, and the bound in the table holds for concurrent runs.
