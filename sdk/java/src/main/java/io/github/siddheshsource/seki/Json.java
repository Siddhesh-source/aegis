package io.github.siddheshsource.seki;

import com.google.gson.JsonArray;
import com.google.gson.JsonElement;
import com.google.gson.JsonObject;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;

/** What goes over the wire. Fields that are not known here are left alone. */
final class Json {
  private Json() {}

  static JsonObject of(Request r) {
    JsonObject descriptors = new JsonObject();
    r.descriptors().forEach(descriptors::addProperty);
    JsonObject out = new JsonObject();
    out.add("descriptors", descriptors);
    out.addProperty("cost", r.cost());
    if (!r.requestId().isEmpty()) {
      out.addProperty("request_id", r.requestId());
    }
    if (!r.namespace().isEmpty()) {
      out.addProperty("namespace", r.namespace());
    }
    return out;
  }

  static Decision decision(JsonObject d) {
    List<Decision.Limit> limits = new ArrayList<>();
    if (d.get("limits") instanceof JsonArray all) {
      for (JsonElement e : all) {
        JsonObject l = e.getAsJsonObject();
        limits.add(
            new Decision.Limit(
                text(l, "policy_id"),
                text(l, "rule"),
                yes(l, "allowed"),
                number(l, "limit"),
                number(l, "remaining"),
                Duration.ofMillis(number(l, "retry_after_ms")),
                Duration.ofMillis(number(l, "reset_after_ms")),
                yes(l, "degraded")));
      }
    }
    return new Decision(
        d.get("allowed").getAsBoolean(),
        text(d, "reason"),
        number(d, "limit"),
        number(d, "remaining"),
        Duration.ofMillis(number(d, "retry_after_ms")),
        text(d, "policy_id"),
        number(d, "policy_version"),
        List.copyOf(limits),
        yes(d, "degraded"));
  }

  static String text(JsonObject o, String name) {
    return o.has(name) ? o.get(name).getAsString() : "";
  }

  private static long number(JsonObject o, String name) {
    return o.has(name) ? o.get(name).getAsLong() : 0;
  }

  private static boolean yes(JsonObject o, String name) {
    return o.has(name) && o.get(name).getAsBoolean();
  }
}
