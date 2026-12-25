# References

What was read on 2026-12-25, and what Aegis takes from it. Statements are summaries of the linked pages.

| Source | What it says | What we do |
|---|---|---|
| [Envoy rate limit service](https://github.com/envoyproxy/ratelimit) | All matching rules are checked and combined. Keeping other counters unchanged when one is over is a setting (`STOP_CACHE_KEY_INCREMENT_WHEN_OVERLIMIT`). Has shadow mode and a local cache of keys over their limit | All-or-nothing is explicit in each policy. Shadow and a refusal cache too |
| Same | Clustered Redis needs pipelining. The default Redis timeout is 10 s | Our deadline is far shorter: a late decision has no value |
| [Envoy RLS protocol](https://www.envoyproxy.io/docs/envoy/latest/api-v3/service/ratelimit/v3/rls.proto) | Domain, descriptors, `hits_addend`. Any descriptor over its limit makes the whole request over | The same mapping (T7) |
| [Redis replication](https://redis.io/docs/latest/operate/oss_and_stack/management/replication/) | Asynchronous. Acknowledged writes can be lost in a failover. `min-replicas-to-write` narrows the window | `standard` states that loss; `strict` uses PostgreSQL |
| [Redis `WAIT`](https://redis.io/docs/latest/commands/wait/) | Does not make Redis strongly consistent | Not sold as a guarantee |
| [Redis Cluster](https://redis.io/docs/latest/operate/oss_and_stack/reference/cluster-spec/) | 16,384 slots. Multi-key operations need one slot; `{tag}` chooses it. Writes can be lost in partitions | Partitions, and refusal of impossible atomic policies |
| [Redis scripting](https://redis.io/docs/latest/develop/programmability/eval-intro/) | Atomic, blocks the server, cache of scripts is volatile, keys must be declared | Bounded scripts, sent again after `NOSCRIPT` |
| [redis-cell](https://github.com/brandur/redis-cell) | GCRA as a module, one key for each call; in best-effort maintenance | Our own script, because we need several limits at once |
| [uber-go/ratelimit](https://github.com/uber-go/ratelimit) | Leaky bucket in one process. `Take` blocks, so it shapes | We police and never block a caller |
| [Kong rate limiting](https://developer.konghq.com/plugins/rate-limiting-advanced/) | Nodes sync counters at an interval; only synchronous mode is accurate. Their example admits 10% too many. Falls back to local limits without Redis | Leases counted beforehand, so the bound is known |
| [Pingora limits](https://docs.rs/pingora-limits/latest/pingora_limits/) | Count-min sketch to estimate frequent items | An option for finding hot keys (T8). Never for deciding |
| [Cloudflare, 2017](https://blog.cloudflare.com/counting-things-a-lot-of-different-things/) | Sliding window counter: 0.003% of 400 million requests judged wrongly | Not used as described there: its worst case lets almost twice the limit through (D-020) |
| [Stripe, 2017](https://stripe.com/blog/rate-limiters) | Rate and concurrency limits, load shedding by priority; fail open, kill switches, dark launches | T5, T6, T8 and T9 |
| [RFC 6585](https://www.rfc-editor.org/rfc/rfc6585) | `429` may carry `Retry-After` and must not be cached | Middleware |
| [IETF RateLimit draft 12](https://www.ietf.org/archive/id/draft-ietf-httpapi-ratelimit-headers-12.txt) | Still a draft (20 November 2026). Parameters were renamed since revision 10 | Optional, versioned |

**Not confirmed from these pages:** Envoy's defaults for timeout and failure mode, which algorithm its rate limit service uses, and Kong's exact formula. Check them before relying on them. The other links in the specification (Kubernetes, OpenTelemetry, Prometheus, Go diagnostics, RFC 9110) are to be read in the ticket that uses them.
