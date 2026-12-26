from __future__ import annotations

import json
import threading
import time

from .types import NO_NODE, Decision, Request

_MOST = 10_000  # sets of descriptors that Local remembers
_PAUSE = 1.0  # nobody knows when a node is back


class Fallback:
    """Decides while no node answers: OPEN, CLOSED or a Local."""

    def __init__(self, allowed: bool) -> None:
        self._allowed = allowed

    def decide(self, request: Request) -> Decision:
        return Decision(self._allowed, NO_NODE, retry_after=0.0 if self._allowed else _PAUSE, degraded=True)


OPEN = Fallback(True)
"""Lets everything through."""

CLOSED = Fallback(False)
"""Refuses everything."""


class Local(Fallback):
    """Lets this process alone allow so much in each window (in seconds), for
    each set of descriptors. It knows nothing of other processes or of what was
    used before."""

    def __init__(self, limit: int, window: float) -> None:
        super().__init__(False)
        if limit < 1 or window <= 0:
            raise ValueError("Local needs a limit and a window")
        self._limit, self._window = limit, window
        self._lock = threading.Lock()
        self._held: dict[str, tuple[float, int]] = {}  # the end of the window, and what is used

    def decide(self, request: Request) -> Decision:
        name = json.dumps([request.namespace, dict(request.descriptors)], sort_keys=True)
        now = time.monotonic()
        with self._lock:
            ends, used = self._held.get(name, (0.0, 0))
            if now >= ends:
                if name not in self._held and len(self._held) >= _MOST:
                    self._held = {n: w for n, w in self._held.items() if now < w[0]}
                    if len(self._held) >= _MOST:
                        return super().decide(request)  # too many callers to tell them apart
                ends, used = now + self._window, 0
            allowed = max(1, request.cost) <= self._limit - used
            if allowed:
                used += max(1, request.cost)
            self._held[name] = (ends, used)
        return Decision(allowed, NO_NODE, self._limit, self._limit - used, 0.0 if allowed else ends - now, degraded=True)
