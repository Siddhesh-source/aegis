# Seki for Go

```sh
go get github.com/Siddhesh-source/seki/sdk/go@main
```

There is no release yet, and the module proxy of Go remembers `@main` for a while. If something is missing, name a commit. The SDK is a module of its own and needs only gRPC.

```go
client, err := seki.New(seki.Options{Address: "seki:8081", Token: token, Fallback: seki.Local(5, time.Minute)})

d, err := client.Decide(ctx, seki.Request{Descriptors: map[string]string{"tenant": "t-7", "user": "u-42", "endpoint": "login"}})
```

- **One client for the program.** Goroutines can share it. It uses gRPC, and all addresses of a DNS name in turn.
- **The fallback decides while no node answers:** `Open()`, `Closed()`, or `Local(...)`, a limit of this client alone. Such a decision is `Degraded`. A `Request` can bring its own `Fallback`. Make a `Local` once, because it counts.
- **Set `ID` if a repetition must not count twice.** Only then does the client ask again, once, within the same `Timeout`.
- **An error is a misuse,** such as a wrong token, or means that `ctx` was cancelled.
- **Client certificate:** `TLS` takes a `tls.Config`.

## Middleware

Package [`limit`](limit) protects a whole handler or gRPC service:

```go
trusted := netip.MustParsePrefix("10.0.0.0/8") // your proxies

protect := limit.HTTP{Client: client, Request: func(r *http.Request) (seki.Request, bool) {
	return seki.Request{Descriptors: map[string]string{"address": limit.Address(r, trusted).String()}}, r.URL.Path != "/healthz"
}}
http.ListenAndServe(":80", protect.Handler(mux))
```

`limit.Address` believes `X-Forwarded-For` only as far as your own proxies wrote it. [What the middleware answers](../../docs/API.md#5-http-middleware)
