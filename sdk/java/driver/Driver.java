import com.google.gson.JsonArray;
import com.google.gson.JsonElement;
import com.google.gson.JsonObject;
import com.google.gson.JsonParser;
import io.github.siddheshsource.seki.Client;
import io.github.siddheshsource.seki.Decision;
import io.github.siddheshsource.seki.Fallback;
import io.github.siddheshsource.seki.Request;
import io.github.siddheshsource.seki.Result;
import io.github.siddheshsource.seki.SekiException;
import java.io.BufferedReader;
import java.io.ByteArrayInputStream;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.security.KeyStore;
import java.security.cert.CertificateFactory;
import java.time.Duration;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import javax.net.ssl.SSLContext;
import javax.net.ssl.TrustManagerFactory;

/** Lets a test in Go use this SDK: a question on each line, and an answer. */
public final class Driver {
  public static void main(String[] args) throws Exception {
    Map<String, Client> clients = new HashMap<>();
    var in = new BufferedReader(new InputStreamReader(System.in, StandardCharsets.UTF_8));
    for (String line = in.readLine(); line != null; line = in.readLine()) {
      JsonObject q = JsonParser.parseString(line).getAsJsonObject();
      String url = q.get("url").getAsString();
      String token = q.get("token").getAsString();
      String mode = q.get("fallback").getAsString();
      String ca = q.get("ca").getAsString();
      SSLContext tls = ca.isEmpty() ? null : trusting(ca);
      Client client = clients.computeIfAbsent(String.join(" ", url, token, mode, ca), name ->
          Client.to(url, switch (mode) {
            case "open" -> Fallback.open();
            case "closed" -> Fallback.closed();
            default -> Fallback.local(2, Duration.ofHours(1));
          }).token(token).tls(tls).timeout(Duration.ofMillis(q.get("timeout_ms").getAsLong())).build());
      Fallback own = q.get("own").getAsString().equals("open") ? Fallback.open() : null;
      JsonObject out = new JsonObject();
      try {
        if (q.has("items")) {
          List<Request> items = new ArrayList<>();
          for (JsonElement i : q.getAsJsonArray("items")) {
            items.add(request(i.getAsJsonObject()).withFallback(own));
          }
          JsonArray results = new JsonArray();
          for (Result r : client.decideBatch(items)) {
            results.add(r.error() != null ? answer(r.error()) : answer(r.decision()));
          }
          out.add("results", results);
        } else {
          out = answer(client.decide(request(q.getAsJsonObject("request")).withFallback(own)));
        }
      } catch (SekiException e) {
        out = answer(e);
      }
      System.out.println(out);
    }
  }

  private static SSLContext trusting(String ca) throws Exception {
    KeyStore store = KeyStore.getInstance(KeyStore.getDefaultType());
    store.load(null, null);
    var pem = new ByteArrayInputStream(ca.getBytes(StandardCharsets.UTF_8));
    store.setCertificateEntry("ca", CertificateFactory.getInstance("X.509").generateCertificate(pem));
    var trust = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm());
    trust.init(store);
    SSLContext tls = SSLContext.getInstance("TLS");
    tls.init(null, trust.getTrustManagers(), null);
    return tls;
  }

  private static Request request(JsonObject q) {
    Map<String, String> descriptors = new HashMap<>();
    if (q.has("descriptors")) {
      q.getAsJsonObject("descriptors").asMap().forEach((k, v) -> descriptors.put(k, v.getAsString()));
    }
    Request r = Request.of(descriptors);
    r = q.has("cost") ? r.withCost(q.get("cost").getAsLong()) : r;
    r = q.has("request_id") ? r.withRequestId(q.get("request_id").getAsString()) : r;
    return q.has("namespace") ? r.withNamespace(q.get("namespace").getAsString()) : r;
  }

  private static JsonObject answer(SekiException e) {
    JsonObject error = new JsonObject();
    error.addProperty("code", e.code());
    error.addProperty("message", e.getMessage());
    JsonObject out = new JsonObject();
    out.add("error", error);
    return out;
  }

  private static JsonObject answer(Decision d) {
    JsonArray limits = new JsonArray();
    for (Decision.Limit l : d.limits()) {
      JsonObject o = numbers(l.allowed(), l.policyId(), l.limit(), l.remaining(), l.retryAfter(), l.degraded());
      o.addProperty("rule", l.rule());
      o.addProperty("reset_after_ms", l.resetAfter().toMillis());
      limits.add(o);
    }
    JsonObject o = numbers(d.allowed(), d.policyId(), d.limit(), d.remaining(), d.retryAfter(), d.degraded());
    o.addProperty("reason", d.reason());
    o.addProperty("policy_version", d.policyVersion());
    o.add("limits", limits);
    JsonObject out = new JsonObject();
    out.add("decision", o);
    return out;
  }

  private static JsonObject numbers(boolean allowed, String policy, long limit, long remaining, Duration retry, boolean degraded) {
    JsonObject o = new JsonObject();
    o.addProperty("allowed", allowed);
    o.addProperty("policy_id", policy);
    o.addProperty("limit", limit);
    o.addProperty("remaining", remaining);
    o.addProperty("retry_after_ms", retry.toMillis());
    o.addProperty("degraded", degraded);
    return o;
  }
}
