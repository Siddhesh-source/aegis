package io.github.siddheshsource.seki;

import java.time.Duration;
import java.util.List;

/**
 * The answer. The numbers are those of the limit that decides.
 *
 * @param reason more can be added: go by allowed
 * @param degraded a failure mode decided, here or in the service
 */
public record Decision(
    boolean allowed,
    String reason,
    long limit,
    long remaining,
    Duration retryAfter,
    String policyId,
    long policyVersion,
    List<Limit> limits,
    boolean degraded) {

  /** The reason of a decision by the fallback. */
  public static final String NO_NODE = "NO_NODE";

  /** What one policy says. */
  public record Limit(
      String policyId,
      String rule,
      boolean allowed,
      long limit,
      long remaining,
      Duration retryAfter,
      Duration resetAfter,
      boolean degraded) {}
}
