import { NO_NODE, type Decision, type Request } from "./types.js";

/** Decides while no node answers: open, closed or a local. */
export type Fallback = (request: Request) => Decision;

const most = 10_000; // sets of descriptors that local remembers
const pause = 1000; // nobody knows when a node is back

function decided(allowed: boolean, retryAfterMs: number, limit = 0, remaining = 0): Decision {
  return { allowed, reason: NO_NODE, limit, remaining, retryAfterMs, policyId: "", policyVersion: 0, limits: [], degraded: true };
}

/** Lets everything through. */
export const open: Fallback = () => decided(true, 0);

/** Refuses everything. */
export const closed: Fallback = () => decided(false, pause);

/**
 * Lets this process alone allow so much in each window, for each set of
 * descriptors. It knows nothing of other processes or of what was used before.
 */
export function local(limit: number, windowMs: number): Fallback {
  if (!(limit >= 1 && windowMs > 0)) throw new RangeError("local needs a limit and a window");
  const held = new Map<string, { ends: number; used: number }>();
  return (request) => {
    const name = JSON.stringify([request.namespace, Object.entries(request.descriptors ?? {}).sort(([a], [b]) => (a < b ? -1 : 1))]);
    const now = performance.now();
    let window = held.get(name);
    if (!window || now >= window.ends) {
      if (!window && held.size >= most) {
        for (const [other, w] of held) if (now >= w.ends) held.delete(other);
        if (held.size >= most) return decided(false, pause); // too many callers to tell them apart
      }
      held.set(name, (window = { ends: now + windowMs, used: 0 }));
    }
    const cost = Math.max(1, request.cost ?? 1);
    const allowed = cost <= limit - window.used;
    if (allowed) window.used += cost;
    return decided(allowed, allowed ? 0 : Math.ceil(window.ends - now), limit, limit - window.used);
  };
}
