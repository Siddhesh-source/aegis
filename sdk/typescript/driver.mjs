// Lets a test in Go use this SDK: a question on each line, and an answer.
import { createInterface } from "node:readline";

import { Client, SekiError, closed, local, open } from "@siddhesh-source/seki";

const clients = new Map();
const own = { open, closed, local: local(2, 3_600_000) };
const request = (asked) => (q) => ({ fallback: own[asked.own], descriptors: q.descriptors, cost: q.cost, requestId: q.request_id, namespace: q.namespace });

function answer(d) {
  if (d instanceof SekiError) return { error: { code: d.code, message: d.message } };
  const snake = (o) => Object.fromEntries(Object.entries(o).map(([k, v]) => [k.replace(/[A-Z]/g, (c) => "_" + c.toLowerCase()), v]));
  return { decision: { ...snake(d), limits: d.limits.map(snake) } };
}

for await (const line of createInterface({ input: process.stdin })) {
  const q = JSON.parse(line);
  const name = JSON.stringify([q.url, q.token, q.fallback, q.ca]);
  if (!clients.has(name)) {
    const fallback = { open, closed, local: local(2, 3_600_000) }[q.fallback];
    clients.set(name, new Client(q.url, { token: q.token, fallback, timeoutMs: q.timeout_ms, tls: q.ca ? { ca: q.ca } : {} }));
  }
  const client = clients.get(name);
  let out;
  try {
    out = q.items ? { results: (await client.decideBatch(q.items.map(request(q)))).map(answer) } : answer(await client.decide(request(q)(q.request)));
  } catch (e) {
    if (!(e instanceof SekiError)) throw e;
    out = answer(e);
  }
  console.log(JSON.stringify(out));
}
