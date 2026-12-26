import com.sun.net.httpserver.HttpServer;
import io.github.siddheshsource.seki.Client;
import io.github.siddheshsource.seki.Decision;
import io.github.siddheshsource.seki.Fallback;
import io.github.siddheshsource.seki.Request;
import java.net.InetSocketAddress;
import java.time.Duration;
import java.util.Map;
import java.util.Objects;
import java.util.concurrent.Executors;

/** An endpoint that Seki protects. docs/GUIDE.md leads here. */
public final class App {
  public static void main(String[] args) throws Exception {
    Client client =
        Client.to(setting("SEKI_URL", "http://127.0.0.1:8080"), Fallback.local(3, Duration.ofHours(1))) // http only on your own machine
            .token(setting("SEKI_TOKEN", "seki_example"))
            .build();

    int port = Integer.parseInt(setting("PORT", "9000"));
    HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", port), 0);
    server.setExecutor(Executors.newCachedThreadPool());
    server.createContext("/login", exchange -> {
      try (exchange) {
        String query = Objects.requireNonNullElse(exchange.getRequestURI().getQuery(), "");
        String user = query.startsWith("user=") ? query.substring(5) : "guest";
        Decision decision = client.decide(Request.of(Map.of("tenant", "large", "user", user, "endpoint", "login")));
        if (!decision.allowed()) {
          exchange.getResponseHeaders().set("Retry-After", String.valueOf(decision.retryAfter().plusMillis(999).toSeconds()));
          exchange.getResponseHeaders().set("Cache-Control", "no-store");
        }
        byte[] text = (decision.allowed() ? "welcome\n" : "too many requests\n").getBytes();
        exchange.sendResponseHeaders(decision.allowed() ? 200 : 429, text.length);
        exchange.getResponseBody().write(text);
      } catch (InterruptedException e) {
        Thread.currentThread().interrupt();
      }
    });
    server.start();
  }

  private static String setting(String name, String otherwise) {
    return Objects.requireNonNullElse(System.getenv(name), otherwise);
  }
}
