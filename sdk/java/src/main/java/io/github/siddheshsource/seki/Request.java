package io.github.siddheshsource.seki;

import java.util.Map;

/**
 * One question.
 *
 * @param requestId makes it safe to ask again, so only then the client does; may be empty
 * @param namespace only if the credential is good for several; may be empty
 * @param fallback instead of the one of the client; may be null
 */
public record Request(Map<String, String> descriptors, long cost, String requestId, String namespace, Fallback fallback) {
  public Request {
    descriptors = Map.copyOf(descriptors);
  }

  /** A request with the cost 1. */
  public static Request of(Map<String, String> descriptors) {
    return new Request(descriptors, 1, "", "", null);
  }

  public Request withCost(long cost) {
    return new Request(descriptors, cost, requestId, namespace, fallback);
  }

  public Request withRequestId(String requestId) {
    return new Request(descriptors, cost, requestId, namespace, fallback);
  }

  public Request withNamespace(String namespace) {
    return new Request(descriptors, cost, requestId, namespace, fallback);
  }

  public Request withFallback(Fallback fallback) {
    return new Request(descriptors, cost, requestId, namespace, fallback);
  }
}
