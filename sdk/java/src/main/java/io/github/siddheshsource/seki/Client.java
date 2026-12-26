package io.github.siddheshsource.seki;

import com.google.gson.JsonArray;
import com.google.gson.JsonObject;
import com.google.gson.JsonParser;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import javax.net.ssl.SSLContext;

/**
 * Asks a Seki service whether a caller may do something now.
 *
 * <p>decide always decides. If no node answers, the fallback does, and the decision says that it is
 * degraded. A {@link SekiException} means that the request or the credential is wrong. To give up
 * early, interrupt the thread.
 *
 * <p>Threads can share a client, and it keeps its connections, so a program needs only one.
 */
public final class Client {
  private static final Set<String> MISUSE =
      Set.of("INVALID_REQUEST", "UNAUTHENTICATED", "FORBIDDEN", "REQUEST_ID_CONFLICT");
  private static final Set<String> PASSING = Set.of("UNAVAILABLE", "DEADLINE_EXCEEDED");

  private static final int PATIENCE = 5; // calls in a row that nobody answers
  private static final long PAUSE = 1_000_000_000; // ns without asking; then one call asks

  private final Object silence = new Object();
  private int failed; // calls in a row that nobody answered
  private long since; // the start of a pause

  private final URI url;
  private final Fallback fallback;
  private final String token;
  private final long timeout; // ns
  private final HttpClient http;

  private Client(Builder b) {
    url = b.url;
    fallback = b.fallback;
    token = b.token;
    timeout = b.timeout.toNanos();
    HttpClient.Builder h = HttpClient.newBuilder().version(HttpClient.Version.HTTP_1_1);
    http = (b.tls == null ? h : h.sslContext(b.tls)).build();
  }

  /**
   * Starts a client.
   *
   * @param url the REST interface, as https://seki:8080. With http nothing is encrypted, and the
   *     token can be read on the way
   * @param fallback decides while no node answers
   */
  public static Builder to(String url, Fallback fallback) {
    return new Builder(URI.create(url), Objects.requireNonNull(fallback, "choose a fallback"));
  }

  /** Settings of a client. */
  public static final class Builder {
    private final URI url;
    private final Fallback fallback;
    private String token = "";
    private Duration timeout = Duration.ofMillis(250);
    private SSLContext tls;

    private Builder(URI url, Fallback fallback) {
      if (url.getHost() == null || !Set.of("http", "https").contains(url.getScheme())) {
        throw new IllegalArgumentException("the url has to be like https://seki:8080");
      }
      this.url = url;
      this.fallback = fallback;
    }

    public Builder token(String token) {
      this.token = token;
      return this;
    }

    /** For one decision with its repetition; 250 ms if not set. */
    public Builder timeout(Duration timeout) {
      if (timeout.isNegative() || timeout.isZero()) {
        throw new IllegalArgumentException("the timeout has to be above 0");
      }
      this.timeout = timeout;
      return this;
    }

    /** Can hold a client certificate, or a CA of your own. */
    public Builder tls(SSLContext tls) {
      this.tls = tls;
      return this;
    }

    public Client build() {
      return new Client(this);
    }
  }

  /** Asks whether a request may go on, and counts it. */
  public Decision decide(Request request) throws InterruptedException {
    try {
      boolean safe = !request.requestId().isEmpty();
      return Json.decision(ask("/v1/decisions", Json.of(request), safe));
    } catch (NoDecision e) {
      return without(request);
    }
  }

  /** Makes up to 100 decisions in one call. Each stands for itself. */
  public List<Result> decideBatch(List<Request> requests) throws InterruptedException {
    JsonArray items = new JsonArray();
    requests.forEach(r -> items.add(Json.of(r)));
    JsonObject body = new JsonObject();
    body.add("items", items);
    JsonArray results = new JsonArray();
    try {
      boolean safe = requests.stream().noneMatch(r -> r.requestId().isEmpty());
      results = ask("/v1/decisions:batch", body, safe).getAsJsonArray("results");
    } catch (NoDecision e) {
      // the fallback decides below
    }
    List<Result> out = new ArrayList<>();
    for (int i = 0; i < requests.size(); i++) {
      JsonObject r = i < results.size() ? results.get(i).getAsJsonObject() : new JsonObject();
      if (r.get("decision") instanceof JsonObject d) {
        out.add(new Result(Json.decision(d), null));
      } else if (r.get("error") instanceof JsonObject e && MISUSE.contains(Json.text(e, "code"))) {
        out.add(new Result(null, new SekiException(Json.text(e, "code"), Json.text(e, "message"))));
      } else {
        out.add(new Result(without(requests.get(i)), null));
      }
    }
    return out;
  }

  private Decision without(Request request) {
    return (request.fallback() == null ? fallback : request.fallback()).decide(request);
  }

  /** Has no stack trace: it is caught here, and there can be many while a node is away. */
  private static final class NoDecision extends Exception {
    private static final long serialVersionUID = 1;
    private final boolean again; // whether another try can help

    private NoDecision(boolean again) {
      super(null, null, false, false);
      this.again = again;
    }
  }

  /**
   * Does not ask at all if nobody has answered for a while. So not every call waits for its whole
   * timeout.
   */
  private JsonObject ask(String path, JsonObject body, boolean safe)
      throws NoDecision, InterruptedException {
    synchronized (silence) {
      if (failed >= PATIENCE) {
        if (System.nanoTime() - since < PAUSE) {
          throw new NoDecision(false);
        }
        since = System.nanoTime(); // the others wait for what this one finds
      }
    }
    try {
      JsonObject answer = attempt(path, body, safe);
      heard(true);
      return answer;
    } catch (NoDecision e) {
      heard(!e.again);
      throw e;
    } catch (SekiException e) {
      heard(true);
      throw e;
    }
  }

  private void heard(boolean yes) {
    synchronized (silence) {
      failed = yes ? 0 : failed + 1;
      since = System.nanoTime();
    }
  }

  /**
   * Asks once, and once more if that is safe and the first try failed. Both together take at most
   * the timeout.
   */
  private JsonObject attempt(String path, JsonObject body, boolean safe)
      throws NoDecision, InterruptedException {
    HttpRequest.Builder b =
        HttpRequest.newBuilder(url.resolve(path))
            .header("Content-Type", "application/json")
            .POST(HttpRequest.BodyPublishers.ofString(body.toString()));
    if (!token.isEmpty()) {
      b.header("Authorization", "Bearer " + token);
    }
    HttpRequest request = b.build();
    long start = System.nanoTime();
    if (safe) {
      try {
        return once(request, timeout / 2);
      } catch (NoDecision e) {
        if (!e.again) {
          throw e;
        }
      }
    }
    return once(request, timeout - (System.nanoTime() - start));
  }

  private JsonObject once(HttpRequest request, long left) throws NoDecision, InterruptedException {
    CompletableFuture<HttpResponse<String>> sent =
        http.sendAsync(request, HttpResponse.BodyHandlers.ofString());
    int status;
    JsonObject answer;
    try {
      HttpResponse<String> response = sent.get(left, TimeUnit.NANOSECONDS);
      status = response.statusCode();
      answer = JsonParser.parseString(response.body()).getAsJsonObject();
    } catch (ExecutionException | TimeoutException | RuntimeException e) {
      throw new NoDecision(true);
    } finally {
      sent.cancel(true); // ends the exchange if it is still under way
    }
    if (status == 200) {
      return answer;
    }
    String code = Json.text(answer, "code");
    if (MISUSE.contains(code)) {
      throw new SekiException(code, Json.text(answer, "detail"));
    }
    throw new NoDecision(PASSING.contains(code));
  }
}
