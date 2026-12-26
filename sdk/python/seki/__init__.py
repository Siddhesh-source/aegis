"""Asks a Seki service whether a caller may do something now.

    client = seki.Client("https://seki:8080", token=token, fallback=seki.OPEN)
    decision = client.decide(seki.Request({"user": user}))
    if not decision.allowed: ...  # come back after decision.retry_after seconds

decide always decides. If no node answers, the fallback does, and the decision
says that it is degraded. A SekiError means that the request or the credential
is wrong.
"""

from .client import Client
from .fallback import CLOSED, OPEN, Fallback, Local
from .types import NO_NODE, Decision, Limit, Request, SekiError

__all__ = ["CLOSED", "NO_NODE", "OPEN", "Client", "Decision", "Fallback", "Limit", "Local", "Request", "SekiError"]
