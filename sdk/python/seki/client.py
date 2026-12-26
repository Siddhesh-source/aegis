from __future__ import annotations

import http.client
import json
import select
import ssl
import threading
import time
from collections import deque
from typing import Any, Sequence
from urllib.parse import urlsplit

from .fallback import Fallback
from .types import Decision, Request, SekiError, _decision

_MISUSE = frozenset({"INVALID_REQUEST", "UNAUTHENTICATED", "FORBIDDEN", "REQUEST_ID_CONFLICT"})
_PASSING = frozenset({"UNAVAILABLE", "DEADLINE_EXCEEDED"})
_PATIENCE = 5  # calls in a row that nobody answers
_PAUSE = 1.0  # seconds without asking after that; then one caller asks
_IDLE = 50.0  # seconds; a node closes a connection after 60


class _NoDecision(Exception):
    """again says whether another try can help."""

    def __init__(self, again: bool) -> None:
        self.again = again


class Client:
    """Asks a service. Threads can share it, and it keeps its connections, so a
    program needs only one. In asyncio, call it with asyncio.to_thread."""

    def __init__(
        self,
        url: str,
        *,
        fallback: Fallback,
        token: str = "",
        timeout: float = 0.25,
        ssl_context: ssl.SSLContext | None = None,
    ) -> None:
        """url is the REST interface, as https://seki:8080. With http nothing is
        encrypted, and the token can be read on the way. timeout is for one
        decision with its repetition, in seconds. ssl_context can hold a client
        certificate."""
        parts = urlsplit(url)
        if parts.scheme not in ("http", "https") or not parts.hostname or parts.path.strip("/"):
            raise ValueError("the url has to be like https://seki:8080")
        if timeout <= 0:
            raise ValueError("the timeout has to be above 0")
        self._host, self._port = parts.hostname, parts.port
        self._tls = (ssl_context or ssl.create_default_context()) if parts.scheme == "https" else None
        self._headers = {"Content-Type": "application/json"}
        if token:
            self._headers["Authorization"] = "Bearer " + token
        self._timeout, self._fallback = timeout, fallback
        self._lock = threading.Lock()
        self._failed, self._until = 0, 0.0  # calls in a row that nobody answered, and the end of a pause
        self._idle: deque[tuple[http.client.HTTPConnection, float]] = deque(maxlen=64)

    def __enter__(self) -> Client:
        return self

    def __exit__(self, *_: object) -> None:
        self.close()

    def close(self) -> None:
        """Ends the connections that nobody uses."""
        while self._idle:
            self._idle.pop()[0].close()

    def decide(self, request: Request) -> Decision:
        """Asks whether a request may go on, and counts it."""
        try:
            return _decision(self._ask("/v1/decisions", request._json(), bool(request.request_id)))
        except _NoDecision:
            return (request.fallback or self._fallback).decide(request)

    def decide_batch(self, requests: Sequence[Request]) -> list[Decision | SekiError]:
        """Makes up to 100 decisions in one call. Each stands for itself: a
        misuse of one item takes the place of its decision."""
        safe = all(r.request_id for r in requests)
        try:
            results = self._ask("/v1/decisions:batch", {"items": [r._json() for r in requests]}, safe)["results"]
        except _NoDecision:
            return [(r.fallback or self._fallback).decide(r) for r in requests]
        out: list[Decision | SekiError] = []
        for request, result in zip(requests, results, strict=True):
            error = result.get("error")
            if not error:
                out.append(_decision(result["decision"]))
            elif error["code"] in _MISUSE:
                out.append(SekiError(error["code"], error["message"]))
            else:
                out.append((request.fallback or self._fallback).decide(request))
        return out

    def _ask(self, path: str, body: Any, safe: bool) -> Any:
        """Does not ask at all if nobody has answered for a while. So not every
        call waits for its whole timeout."""
        with self._lock:
            if self._failed >= _PATIENCE:
                if time.monotonic() < self._until:
                    raise _NoDecision(again=False)
                self._until = time.monotonic() + _PAUSE  # the others wait for what this one finds
        heard = True
        try:
            return self._try(path, body, safe)
        except _NoDecision as e:
            heard = not e.again
            raise
        finally:
            with self._lock:
                self._failed = 0 if heard else self._failed + 1
                self._until = time.monotonic() + _PAUSE

    def _try(self, path: str, body: Any, safe: bool) -> Any:
        """Asks once, and once more if that is safe and the first try failed.
        Both together take at most the timeout."""
        text = json.dumps(body).encode()
        end = time.monotonic() + self._timeout
        if safe:
            try:
                return self._once(path, text, end - self._timeout / 2)
            except _NoDecision as e:
                if not e.again:
                    raise
        return self._once(path, text, end)

    def _once(self, path: str, text: bytes, end: float) -> Any:
        connection = self._connection()
        try:
            connection.timeout = _left(end)
            if connection.sock is None:
                connection.connect()
            sock = connection.sock
            sock.settimeout(_left(end))
            connection.request("POST", path, text, self._headers)
            sock.settimeout(_left(end))
            response = connection.getresponse()
            parts = []
            while not response.isclosed():
                sock.settimeout(_left(end))
                parts.append(response.read1())
            answer = json.loads(b"".join(parts))
        except (OSError, http.client.HTTPException, ValueError):
            connection.close()
            raise _NoDecision(again=True) from None
        except BaseException:
            connection.close()
            raise
        self._idle.append((connection, time.monotonic()))
        if response.status == 200:
            return answer
        code = answer.get("code", "")
        if code in _MISUSE:
            raise SekiError(code, answer.get("detail", ""))
        raise _NoDecision(again=code in _PASSING)

    def _connection(self) -> http.client.HTTPConnection:
        while True:
            try:
                connection, used = self._idle.pop()
            except IndexError:
                break
            # One that can be read without a question was closed by the node.
            if connection.sock and time.monotonic() - used < _IDLE and not _readable(connection.sock):
                return connection
            connection.close()
        if self._tls:
            return http.client.HTTPSConnection(self._host, self._port, context=self._tls)
        return http.client.HTTPConnection(self._host, self._port)


def _left(end: float) -> float:
    left = end - time.monotonic()
    if left <= 0:
        raise TimeoutError
    return left


def _readable(sock: Any) -> bool:
    if hasattr(select, "poll"):  # select fails with many open files
        p = select.poll()
        p.register(sock, select.POLLIN)
        return bool(p.poll(0))
    return bool(select.select([sock], [], [], 0)[0])
