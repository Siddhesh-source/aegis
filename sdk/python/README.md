# Seki for Python

Python 3.10 or later, without other packages. It is not published yet:

```sh
pip install "git+https://github.com/Siddhesh-source/seki#subdirectory=sdk/python"
```

```python
import seki

client = seki.Client("https://seki:8080", token=token, fallback=seki.Local(limit=5, window=60))

decision = client.decide(seki.Request({"tenant": "t-7", "user": "u-42", "endpoint": "login"}))
if not decision.allowed:
    return "Too many requests", 429, {"Retry-After": str(math.ceil(decision.retry_after))}
```

- **One client for the program.** Threads can share it. In `asyncio`, use `await asyncio.to_thread(client.decide, request)`.
- **`fallback` decides while no node answers:** `OPEN`, `CLOSED`, or `Local`, a limit of this process alone. Such a decision is `degraded`. A `Request` can bring its own `fallback`. Make a `Local` once, because it counts.
- **Set a `request_id` if a repetition must not count twice.** Only then does the client ask again, once, within the same `timeout`.
- **`SekiError` is a misuse,** such as a wrong token. Trying again does not help.
- **Client certificate:** pass an `ssl.SSLContext` that has loaded it.
