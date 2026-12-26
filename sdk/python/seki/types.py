from __future__ import annotations

from dataclasses import dataclass, field
from typing import TYPE_CHECKING, Any, Mapping

if TYPE_CHECKING:
    from .fallback import Fallback

NO_NODE = "NO_NODE"
"""The reason of a decision by the fallback."""


class SekiError(Exception):
    """A misuse: asking again changes nothing.

    code is INVALID_REQUEST, UNAUTHENTICATED, FORBIDDEN or REQUEST_ID_CONFLICT.
    """

    def __init__(self, code: str, message: str) -> None:
        super().__init__(f"{code}: {message}")
        self.code = code
        self.message = message


@dataclass(frozen=True)
class Request:
    """One question."""

    descriptors: Mapping[str, str] = field(default_factory=dict)
    cost: int = 1
    request_id: str = ""  # makes it safe to ask again, so only then the client does
    namespace: str = ""  # only if the credential is good for several
    fallback: Fallback | None = None  # instead of the one of the client

    def _json(self) -> dict[str, Any]:
        out: dict[str, Any] = {"descriptors": dict(self.descriptors), "cost": self.cost}
        if self.request_id:
            out["request_id"] = self.request_id
        if self.namespace:
            out["namespace"] = self.namespace
        return out


@dataclass(frozen=True)
class Limit:
    """What one policy says. Times are in seconds."""

    policy_id: str
    rule: str
    allowed: bool
    limit: int
    remaining: int
    retry_after: float
    reset_after: float
    degraded: bool


@dataclass(frozen=True)
class Decision:
    """The answer. The numbers are those of the limit that decides."""

    allowed: bool
    reason: str  # more can be added: go by allowed
    limit: int = 0
    remaining: int = 0
    retry_after: float = 0.0  # seconds
    policy_id: str = ""
    policy_version: int = 0
    limits: tuple[Limit, ...] = ()
    degraded: bool = False  # a failure mode decided, here or in the service


def _decision(d: Mapping[str, Any]) -> Decision:
    return Decision(
        allowed=d["allowed"],
        reason=d["reason"],
        limit=d.get("limit", 0),
        remaining=d.get("remaining", 0),
        retry_after=d.get("retry_after_ms", 0) / 1000,
        policy_id=d.get("policy_id", ""),
        policy_version=d.get("policy_version", 0),
        degraded=d.get("degraded", False),
        limits=tuple(
            Limit(
                policy_id=n["policy_id"],
                rule=n.get("rule", ""),
                allowed=n["allowed"],
                limit=n.get("limit", 0),
                remaining=n.get("remaining", 0),
                retry_after=n.get("retry_after_ms", 0) / 1000,
                reset_after=n.get("reset_after_ms", 0) / 1000,
                degraded=n.get("degraded", False),
            )
            for n in d.get("limits") or ()
        ),
    )
