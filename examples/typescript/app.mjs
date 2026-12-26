// An endpoint that Seki protects. docs/GUIDE.md leads here.
import { createServer } from "node:http";

import { Client, local } from "@siddhesh-source/seki";

const client = new Client(process.env.SEKI_URL ?? "http://127.0.0.1:8080", { // http only on your own machine
  token: process.env.SEKI_TOKEN ?? "seki_example",
  fallback: local(3, 3_600_000),
});

createServer(async (request, response) => {
  try {
    const user = new URL(request.url, "http://localhost").searchParams.get("user") || "guest";
    const decision = await client.decide({ descriptors: { tenant: "large", user, endpoint: "login" } });
    if (decision.allowed) {
      response.end("welcome\n");
      return;
    }
    response.writeHead(429, { "Retry-After": Math.ceil(decision.retryAfterMs / 1000), "Cache-Control": "no-store" });
    response.end("too many requests\n");
  } catch (error) { // a misuse, such as a wrong token
    console.error(error);
    response.writeHead(500).end();
  }
}).listen(process.env.PORT ?? 9000, "127.0.0.1");
