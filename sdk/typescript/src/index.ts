/**
 * Asks a Seki service whether a caller may do something now.
 *
 *     const client = new Client("https://seki:8080", { token, fallback: open });
 *     const decision = await client.decide({ descriptors: { user } });
 *     if (!decision.allowed) { } // come back after decision.retryAfterMs
 *
 * decide always decides. If no node answers, the fallback does, and the
 * decision says that it is degraded. A SekiError means that the request or the
 * credential is wrong.
 */
export { Client, type Options } from "./client.js";
export { closed, local, open, type Fallback } from "./fallback.js";
export { NO_NODE, SekiError, type Decision, type Limit, type Request } from "./types.js";
