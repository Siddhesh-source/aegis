# Seki for TypeScript and JavaScript

Node.js 20 or later, without other packages. It is not published yet, so build the package first:

```sh
git clone https://github.com/Siddhesh-source/seki && cd seki/sdk/typescript
npm ci && npm pack          # makes siddhesh-source-seki-0.1.0.tgz
cd /your/project && npm install /path/to/siddhesh-source-seki-0.1.0.tgz
```

```ts
import { Client, local } from "@siddhesh-source/seki";

const client = new Client("https://seki:8080", { token, fallback: local(5, 60_000) });

const decision = await client.decide({ descriptors: { tenant: "t-7", user: "u-42", endpoint: "login" } });
if (!decision.allowed) {
  response.writeHead(429, { "Retry-After": Math.ceil(decision.retryAfterMs / 1000) }).end();
}
```

- **One client for the program.** It keeps its connections.
- **`fallback` decides while no node answers:** `open`, `closed`, or `local`, a limit of this process alone. Such a decision is `degraded`. A request can bring its own `fallback`. Make a `local` once, because it counts.
- **Set a `requestId` if a repetition must not count twice.** Only then does the client ask again, once, within the same `timeoutMs`.
- **`SekiError` is a misuse,** such as a wrong token. Trying again does not help.
- **To give up early,** pass an `AbortSignal` as the second argument.
- **Client certificate:** `tls: { cert, key }`. A CA of your own: `tls: { ca }`.
