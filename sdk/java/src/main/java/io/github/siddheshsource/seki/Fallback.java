package io.github.siddheshsource.seki;

import java.time.Duration;
import java.util.HashMap;
import java.util.List;
import java.util.Map;

/** Decides while no node answers. */
@FunctionalInterface
public interface Fallback {
  Decision decide(Request request);

  /** Lets everything through. */
  static Fallback open() {
    return request -> decided(true, Duration.ZERO, 0, 0);
  }

  /** Refuses everything. */
  static Fallback closed() {
    return request -> decided(false, Local.PAUSE, 0, 0);
  }

  /**
   * Lets this client alone allow so much in each window, for each set of descriptors. It knows
   * nothing of other clients or of what was used before.
   */
  static Fallback local(long limit, Duration window) {
    if (limit < 1 || window.isNegative() || window.isZero()) {
      throw new IllegalArgumentException("local needs a limit and a window");
    }
    return new Local(limit, window.toNanos());
  }

  private static Decision decided(boolean allowed, Duration retryAfter, long limit, long left) {
    return new Decision(allowed, Decision.NO_NODE, limit, left, retryAfter, "", 0, List.of(), true);
  }

  /** The state of {@link #local}. */
  final class Local implements Fallback {
    private static final int MOST = 10_000; // sets of descriptors that it remembers
    private static final Duration PAUSE = Duration.ofSeconds(1); // nobody knows when a node is back

    private record Name(String namespace, Map<String, String> descriptors) {}

    private static final class Window {
      private final long start;
      private long used;

      private Window(long start) {
        this.start = start;
      }
    }

    private final long limit;
    private final long window;
    private final Map<Name, Window> held = new HashMap<>();

    private Local(long limit, long window) {
      this.limit = limit;
      this.window = window;
    }

    @Override
    public synchronized Decision decide(Request request) {
      Name name = new Name(request.namespace(), request.descriptors());
      long now = System.nanoTime();
      Window w = held.get(name);
      if (w == null || now - w.start >= window) {
        if (w == null && held.size() >= MOST) {
          held.values().removeIf(other -> now - other.start >= window);
          if (held.size() >= MOST) {
            return decided(false, PAUSE, 0, 0); // too many callers to tell them apart
          }
        }
        w = new Window(now);
        held.put(name, w);
      }
      long cost = Math.max(1, request.cost());
      boolean allowed = cost <= limit - w.used;
      if (allowed) {
        w.used += cost;
      }
      Duration retry = allowed ? Duration.ZERO : Duration.ofNanos(window - (now - w.start));
      return decided(allowed, retry, limit, limit - w.used);
    }
  }
}
