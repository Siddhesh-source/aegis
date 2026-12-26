# Seki for Java

Java 17 or later. It needs only Gson. It is not published yet, so install it into your local repository first:

```sh
git clone https://github.com/Siddhesh-source/seki && mvn -f seki/sdk/java/pom.xml install
```

```xml
<dependency>
  <groupId>io.github.siddhesh-source</groupId>
  <artifactId>seki-client</artifactId>
  <version>0.1.0-SNAPSHOT</version>
</dependency>
```

```java
Client client = Client.to("https://seki:8080", Fallback.local(5, Duration.ofMinutes(1))).token(token).build();

Decision decision = client.decide(Request.of(Map.of("tenant", "t-7", "user", "u-42", "endpoint", "login")));
if (!decision.allowed()) {
  response.setHeader("Retry-After", String.valueOf(decision.retryAfter().plusMillis(999).toSeconds()));
  response.sendError(429);
}
```

- **One client for the program.** Threads can share it.
- **The fallback decides while no node answers:** `Fallback.open()`, `closed()`, or `local(...)`, a limit of this client alone. Such a decision is `degraded`. A request can bring its own (`withFallback`). Make a `local` once, because it counts.
- **Set a request ID if a repetition must not count twice** (`withRequestId`). Only then does the client ask again, once, within the same timeout.
- **`SekiException` is a misuse,** such as a wrong token. Trying again does not help.
- **To give up early,** interrupt the thread.
- **Client certificate:** pass an `SSLContext` that has loaded it to `tls`.
