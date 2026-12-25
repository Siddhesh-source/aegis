# Algorithms

What each algorithm promises, and at what cost. The code is in [`internal/algorithm`](../internal/algorithm): one Redis script for each, and a plain Go model that it is compared with.

## 1. Rules for all six

- **Time** is the clock of the storage backend: `TIME` in Redis, `clock_timestamp()` in PostgreSQL. A node's clock never enters a shared decision.
- **Units** are whole microseconds and whole parts of a token (§3). Every stored number is whole.
- **A clock that goes back:** every state keeps the latest time it has seen, and uses that if the clock shows less. Callers may wait longer. Nobody gains quota.
- **A clock that jumps forward** gives quota early, once, by the size of the jump. A failover to a server with another clock does the same.
- **Numbers:** values in Redis scripts are doubles, exact up to 2^53. A limit whose largest intermediate value could pass that is invalid. `Limit.Validate` has the borders; times are safe until after the year 2100.
- **Cost** is a whole number from 1 to the capacity of the limit. Zero, negative and larger costs are invalid requests, not refusals.
- **Expiry:** state expires only when it equals no state at all, plus one second.
- **A refusal changes nothing** in the state of the limit.
- **Changing algorithm** starts new state under a new key. Changing only the numbers keeps the state where the table below says so. The time since the last admitted request then counts at the new rate, and a state that has already expired stays forgotten.
- **Waiting exactly the retry time** is enough if nobody else asks meanwhile, and one microsecond less is not.

`L` is the limit, `W` the window, `r` the rate per second, `b` the burst, `c` the cost, `T` any stretch of time.

| Algorithm | Exact? | Most admitted in any stretch | State | Time | New numbers keep the state |
|---|---|---|---|---|---|
| Fixed window | Exact per window | Up to `2L` in a stretch of `W` across an edge | One counter | O(1) | Yes, if `W` is the same |
| Token bucket | Exact | `b + r × T` | Tokens, time | O(1) | Yes, capped at the new burst |
| Sliding window counter | **Approximate, on the safe side** | `L` in every stretch of `W`; may refuse for up to `W/32` too long | At most 33 counters | O(1) | Yes, if `W` is the same |
| Sliding window log | Exact | `L` in every stretch of `W` | One entry per admitted request | O(log n) allowed, O(log² n) refused, plus at most 100 removals | Yes, if `W` is the same |
| Leaky bucket | Exact | `b + r × T` | Level, time | O(1) | Yes, capped |
| GCRA | Exact | `b + r × T` | One time | O(1) | Yes |

"Exact" always means: while the backend keeps its data ([`CONSISTENCY.md`](CONSISTENCY.md)).

## 2. Fixed window

`window = floor(now / W)`, aligned to the Unix epoch or, for days and months, to a stated time zone. State is the start of the window and its count. The script finds the edges itself. Days and months differ in length, so the caller sends the edges around its own time; if Redis lives in another window, the script counts nothing and asks for the right ones. Allowed if `count + c <= L`. Retry after the window ends.

**Weakness:** `L` at the end of one window and `L` at the start of the next.

## 3. Token bucket

```text
gain / unit = count / period, in lowest terms
tokens  = min(b × unit, tokens + elapsed × gain)
allowed = tokens >= c × unit
retry   = ceil((c × unit - tokens) / gain)
```

One token is `unit` parts, so a whole number of parts comes back each microsecond and **nothing is rounded**. When the rate changes, tokens are converted to the new parts, rounded down.

## 4. Sliding window counter

```text
slot    = ceil(W / 32)
used    = sum of all slots that still touch the window, each in full
allowed = used + c <= L
```

A slot counts until its last microsecond has left the window, as if everything in it had come that late.

- **It never allows too much.** At any moment, everything admitted in the last `W` lies in a slot that is counted in full. So no timing gets more than `L` into any stretch of `W`.
- **The price** is patience. A request may count for up to one slot too long: at most `W/32`, about 3% of the window. It refuses only what an exact log over `W` plus one slot would refuse too.
- **Why not the usual way?** The [well-known version](https://blog.cloudflare.com/counting-things-a-lot-of-different-things/) keeps two counts and assumes that the requests of the last window came evenly. Somebody who sends everything at the end of one window gets almost `2L` through. For ordinary traffic that is rare, but a limiter also meets people who try ([D-020](DECISIONS.md)).

A limit of 100 a minute, 2,000 minutes of made-up traffic, against an exact log on the same traffic:

| Traffic | Requests | Admitted | An exact log admits | Most in any minute | Wrongly allowed | Wrongly refused |
|---|---|---|---|---|---|---|
| Even, 90% of the limit | 180,162 | 173,743 | 175,073 | 100 | 0 | 5,318 |
| Even, 100% of the limit | 200,053 | 182,499 | 184,894 | 100 | 0 | 14,618 |
| Even, 200% of the limit | 400,502 | 193,519 | 198,064 | 100 | 0 | 190,356 |
| Even, 1000% of the limit | 2,001,477 | 194,000 | 199,800 | 100 | 0 | 237,966 |
| Bursts | 173,697 | 89,443 | 90,112 | 100 | 0 | 2,949 |
| Hostile | 1,401,000 | 101,000 | 101,000 | 100 | 0 | 38,000 |

"Hostile" sends everything at the end of one minute, then steadily in the next. Wrongly refused requests are near the limit, where the older slot still counts. Raw: [`sliding-counter-error.json`](../bench/results/raw/sliding-counter-error.json), from `go run ./cmd/state -errors`.

## 5. Sliding window log

A sorted set holds each admitted request, scored by time. Each entry carries the sum of all costs up to itself, so the content of the window is the difference of two entries. Retry when enough old cost has left the window, found by bisection.

Its memory grows with `L`. So `L` is capped (10,000 entries per key at first), and a larger limit is refused with a hint to use another algorithm. At most 100 old entries are removed in one call, so none can block Redis for long. The set never holds more than about twice the limit.

## 6. Leaky bucket

Aegis uses it for **policing:** a request that would overflow the bucket is refused, never queued.

```text
level   = max(0, level - elapsed × r)     -- in parts, as in §3
allowed = c <= b - level
```

When the rate changes, the level is converted, rounded up.

**Honest note:** as a meter, this is the token bucket seen from the other side, and it admits the same requests. It exists for teams that think in levels. Shaping, which delays requests, would need a queue in Aegis for other people's traffic, so it is not offered.

## 7. GCRA

One number, the **theoretical arrival time** (TAT): when the caller would be back to a full burst.

```text
interval  = ceil(period / count)      -- rounded up, so the rate is never above the stated one, and at most 1% below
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
| Fixed window, sliding counter | Subtract from the window or slot it was counted in, if that is still stored |
| Sliding log | Remove the entry by its ID |

A state gives back only what it holds: not after it has expired, not if its unit has changed, and a log only if at most 100 entries came later. Otherwise the quota is lost for a while.

**In PostgreSQL** the same rules run as functions in the database, compared with the same models. A strict log holds at most 1,000 requests, as PostgreSQL writes the whole log each time.

**One exception to "a clock that goes back gives nothing":** GCRA keeps one number and does not know the latest time. If the clock goes back between counting and giving back, which are milliseconds apart, a caller can gain at most that step.

It happens at most once per request ID. Until then others may be refused needlessly. If it is lost, quota is wasted. Neither admits too many.

## 9. Proof

| Claim | Evidence |
|---|---|
| Script and model agree on 1,000,000 random steps each, with weights, a clock that goes back and new numbers | [B02](../bench/results/B02.json), by [this comparison](../internal/algorithm/replay/replay.go) |
| The bounds of §1 hold, retry times are exact, expiry loses nothing | [Test of the models](../internal/algorithm/model_test.go) |
| 1,000 requests at once on a limit of 100 admit 100, a hundred times in a row | [Test on Redis](../internal/algorithm/redis_test.go) |
| No timing beats the sliding counter | [Test of the models](../internal/algorithm/model_test.go), `TestSlidingCounterCannotBeGamed` |
| The tests notice when a rule is missing | [Guards](../cmd/guards/list.go) |
| An active GCRA key is small | [B03](../bench/results/B03.json) |
