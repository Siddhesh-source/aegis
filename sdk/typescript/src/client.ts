import * as http from "node:http";
import * as https from "node:https";

import type { Fallback } from "./fallback.js";
import { SekiError, decision, type Answer, type Decision, type Request } from "./types.js";

export interface Options {
  /** Decides while no node answers. It has to be chosen. */
  readonly fallback: Fallback;
  readonly token?: string;
  /** For one decision with its repetition; 250 if not set. */
  readonly timeoutMs?: number;
  /** For https: a CA (ca), or a client certificate (cert and key). */
  readonly tls?: https.AgentOptions;
}

const misuse = new Set(["INVALID_REQUEST", "UNAUTHENTICATED", "FORBIDDEN", "REQUEST_ID_CONFLICT"]);
const passing = new Set(["UNAVAILABLE", "DEADLINE_EXCEEDED"]);
const patience = 5; // calls in a row that nobody answers
const pause = 1000; // ms without asking after that; then one call asks
const idle = 50_000; // ms; a node closes a connection after 60 s

/** again says whether another try can help. */
class NoDecision extends Error {
  readonly again: boolean;
  constructor(again: boolean) {
    super("no decision");
    this.again = again;
  }
}

interface Failure {
  code: string;
  message: string;
}

/** Asks a service. It keeps its connections, so a program needs only one. */
export class Client {
  readonly #base: URL;
  readonly #options: Options;
  readonly #timeout: number;
  readonly #agent: http.Agent;
  #failed = 0; // calls in a row that nobody answered
  #until = 0; // the end of a pause

  /**
   * url is the REST interface, as https://seki:8080. With http nothing is
   * encrypted, and the token can be read on the way.
   */
  constructor(url: string, options: Options) {
    this.#base = new URL(url);
    if (!/^https?:$/.test(this.#base.protocol) || this.#base.pathname !== "/") throw new TypeError("the url has to be like https://seki:8080");
    if (typeof options?.fallback !== "function") throw new TypeError("choose a fallback: open, closed or local");
    this.#timeout = options.timeoutMs ?? 250;
    if (!(this.#timeout > 0)) throw new RangeError("the timeout has to be above 0");
    this.#options = options;
    const keep = { keepAlive: true, timeout: idle };
    this.#agent = this.#base.protocol === "https:" ? new https.Agent({ ...options.tls, ...keep }) : new http.Agent(keep);
  }

  /** Ends the connections. */
  close(): void {
    this.#agent.destroy();
  }

  /** Asks whether a request may go on, and counts it. Rejects if signal aborts. */
  async decide(request: Request, signal?: AbortSignal): Promise<Decision> {
    try {
      return decision((await this.#ask("/v1/decisions", body(request), !!request.requestId, signal)) as Answer);
    } catch (e) {
      if (e instanceof NoDecision) return (request.fallback ?? this.#options.fallback)(request);
      throw e;
    }
  }

  /**
   * Makes up to 100 decisions in one call. Each stands for itself: a misuse of
   * one item takes the place of its decision.
   */
  async decideBatch(requests: readonly Request[], signal?: AbortSignal): Promise<(Decision | SekiError)[]> {
    const safe = requests.every((r) => r.requestId);
    let results: { decision?: Answer; error?: Failure }[];
    try {
      ({ results } = (await this.#ask("/v1/decisions:batch", { items: requests.map(body) }, safe, signal)) as { results: typeof results });
    } catch (e) {
      if (!(e instanceof NoDecision)) throw e;
      results = [];
    }
    return requests.map((request, i) => {
      const { decision: d, error } = results[i] ?? {};
      if (d) return decision(d);
      return error && misuse.has(error.code) ? new SekiError(error.code, error.message) : (request.fallback ?? this.#options.fallback)(request);
    });
  }

  /**
   * Does not ask at all if nobody has answered for a while. So not every call
   * waits for its whole timeout.
   */
  async #ask(path: string, what: unknown, safe: boolean, signal?: AbortSignal): Promise<unknown> {
    signal?.throwIfAborted();
    if (this.#failed >= patience) {
      if (performance.now() < this.#until) throw new NoDecision(false);
      this.#until = performance.now() + pause; // the others wait for what this one finds
    }
    try {
      const answer = await this.#try(path, what, safe, signal);
      this.#failed = 0;
      return answer;
    } catch (e) {
      if (e instanceof NoDecision && e.again) {
        this.#failed++;
        this.#until = performance.now() + pause;
      } else if (!signal?.aborted) {
        this.#failed = 0;
      }
      throw e;
    }
  }

  /**
   * Asks once, and once more if that is safe and the first try failed. Both
   * together take at most the timeout.
   */
  async #try(path: string, what: unknown, safe: boolean, signal?: AbortSignal): Promise<unknown> {
    const text = JSON.stringify(what);
    const end = performance.now() + this.#timeout;
    if (safe) {
      try {
        return await this.#once(path, text, this.#timeout / 2, signal);
      } catch (e) {
        if (!(e instanceof NoDecision && e.again)) throw e;
      }
    }
    return this.#once(path, text, end - performance.now(), signal);
  }

  async #once(path: string, text: string, ms: number, signal?: AbortSignal): Promise<unknown> {
    signal?.throwIfAborted();
    let status: number | undefined;
    let answer: unknown;
    try {
      [status, answer] = await this.#send(path, text, ms, signal);
    } catch {
      signal?.throwIfAborted();
      throw new NoDecision(true);
    }
    if (status === 200) return answer;
    const { code = "", detail = "" } = answer as { code?: string; detail?: string };
    if (misuse.has(code)) throw new SekiError(code, detail);
    throw new NoDecision(passing.has(code));
  }

  #send(path: string, text: string, ms: number, signal?: AbortSignal): Promise<[number | undefined, unknown]> {
    return new Promise((resolve, reject) => {
      const headers: http.OutgoingHttpHeaders = { "Content-Type": "application/json", "Content-Length": Buffer.byteLength(text) };
      if (this.#options.token) headers["Authorization"] = `Bearer ${this.#options.token}`;
      const { request } = this.#base.protocol === "https:" ? https : http;
      const sent = request(new URL(path, this.#base), { method: "POST", agent: this.#agent, headers, signal }, (response) => {
        const parts: Buffer[] = [];
        response.on("data", (part: Buffer) => parts.push(part));
        response.on("error", reject);
        response.on("end", () => {
          try {
            resolve([response.statusCode, JSON.parse(Buffer.concat(parts).toString())]);
          } catch (e) {
            reject(e);
          }
        });
      });
      const timer = setTimeout(() => sent.destroy(new Error("timeout")), Math.max(1, ms));
      sent.on("error", reject);
      sent.on("close", () => {
        clearTimeout(timer);
        reject(new Error("closed")); // changes nothing after an answer
      });
      sent.end(text);
    });
  }
}

function body(r: Request): object {
  return { descriptors: r.descriptors, cost: r.cost, request_id: r.requestId, namespace: r.namespace };
}
