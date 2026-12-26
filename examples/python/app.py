"""An endpoint that Seki protects. docs/GUIDE.md leads here."""

import math
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlsplit

import seki

client = seki.Client(
    os.environ.get("SEKI_URL", "http://127.0.0.1:8080"),  # http only on your own machine
    token=os.environ.get("SEKI_TOKEN", "seki_example"),
    fallback=seki.Local(limit=3, window=3600),
)


class App(BaseHTTPRequestHandler):
    def do_GET(self):
        user = parse_qs(urlsplit(self.path).query).get("user", ["guest"])[0]
        decision = client.decide(seki.Request({"tenant": "large", "user": user, "endpoint": "login"}))
        if decision.allowed:
            self.send_response(200)
        else:
            self.send_response(429)
            self.send_header("Retry-After", str(math.ceil(decision.retry_after)))
            self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(b"welcome\n" if decision.allowed else b"too many requests\n")


ThreadingHTTPServer(("127.0.0.1", int(os.environ.get("PORT", "9000"))), App).serve_forever()
