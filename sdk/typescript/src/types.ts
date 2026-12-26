import type { Fallback } from "./fallback.js";

/** The reason of a decision by the fallback. */
export const NO_NODE = "NO_NODE";

/** A misuse: asking again changes nothing. */
export class SekiError extends Error {
  override readonly name = "SekiError";
  /** INVALID_REQUEST, UNAUTHENTICATED, FORBIDDEN or REQUEST_ID_CONFLICT */
  readonly code: string;

  constructor(code: string, message: string) {
    super(message);
    this.code = code;
  }
}

/** One question. */
export interface Request {
  readonly descriptors?: Readonly<Record<string, string>>;
  /** 1 if not set */
  readonly cost?: number;
  /** Makes it safe to ask again, so only then the client does. */
  readonly requestId?: string;
  /** Only if the credential is good for several. */
  readonly namespace?: string;
  /** Instead of the one of the client. */
  readonly fallback?: Fallback;
}

/** What one policy says. */
export interface Limit {
  readonly policyId: string;
  readonly rule: string;
  readonly allowed: boolean;
  readonly limit: number;
  readonly remaining: number;
  readonly retryAfterMs: number;
  readonly resetAfterMs: number;
  readonly degraded: boolean;
}

/** The answer. The numbers are those of the limit that decides. */
export interface Decision {
  readonly allowed: boolean;
  /** More can be added: go by allowed. */
  readonly reason: string;
  readonly limit: number;
  readonly remaining: number;
  readonly retryAfterMs: number;
  readonly policyId: string;
  readonly policyVersion: number;
  readonly limits: readonly Limit[];
  /** A failure mode decided, here or in the service. */
  readonly degraded: boolean;
}

/** What the service sends. A field without a value can be left out. */
export interface Answer {
  allowed: boolean;
  reason: string;
  limit?: number;
  remaining?: number;
  retry_after_ms?: number;
  policy_id?: string;
  policy_version?: number;
  degraded?: boolean;
  limits?: {
    policy_id: string;
    rule?: string;
    allowed: boolean;
    limit?: number;
    remaining?: number;
    retry_after_ms?: number;
    reset_after_ms?: number;
    degraded?: boolean;
  }[];
}

export function decision(d: Answer): Decision {
  return {
    allowed: d.allowed,
    reason: d.reason,
    limit: d.limit ?? 0,
    remaining: d.remaining ?? 0,
    retryAfterMs: d.retry_after_ms ?? 0,
    policyId: d.policy_id ?? "",
    policyVersion: d.policy_version ?? 0,
    degraded: d.degraded ?? false,
    limits: (d.limits ?? []).map((l) => ({
      policyId: l.policy_id,
      rule: l.rule ?? "",
      allowed: l.allowed,
      limit: l.limit ?? 0,
      remaining: l.remaining ?? 0,
      retryAfterMs: l.retry_after_ms ?? 0,
      resetAfterMs: l.reset_after_ms ?? 0,
      degraded: l.degraded ?? false,
    })),
  };
}
