"""Lets a test in Go use this SDK: a question on each line, and an answer."""

import json
import ssl
import sys

import seki

FALLBACKS = {"open": lambda: seki.OPEN, "closed": lambda: seki.CLOSED, "local": lambda: seki.Local(2, 3600)}
clients = {}
own = {name: make() for name, make in FALLBACKS.items()}


def request(q, asked):
    return seki.Request(q.get("descriptors", {}), q.get("cost", 1), q.get("request_id", ""), q.get("namespace", ""), own.get(asked["own"]))


def answer(d):
    if isinstance(d, seki.SekiError):
        return {"error": {"code": d.code, "message": d.message}}
    limits = [
        {**vars(n), "retry_after_ms": round(n.retry_after * 1000), "reset_after_ms": round(n.reset_after * 1000)}
        for n in d.limits
    ]
    return {"decision": {**vars(d), "limits": limits, "retry_after_ms": round(d.retry_after * 1000)}}


for line in sys.stdin:
    q = json.loads(line)
    name = (q["url"], q["token"], q["fallback"], q["ca"])
    if name not in clients:
        clients[name] = seki.Client(
            q["url"],
            token=q["token"],
            fallback=FALLBACKS[q["fallback"]](),
            timeout=q["timeout_ms"] / 1000,
            ssl_context=ssl.create_default_context(cadata=q["ca"]) if q["ca"] else None,
        )
    try:
        if "items" in q:
            out = {"results": [answer(d) for d in clients[name].decide_batch([request(i, q) for i in q["items"]])]}
        else:
            out = answer(clients[name].decide(request(q["request"], q)))
    except seki.SekiError as e:
        out = answer(e)
    print(json.dumps(out), flush=True)
