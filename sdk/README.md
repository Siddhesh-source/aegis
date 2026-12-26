# SDKs

| Language | Talks | Needs |
|---|---|---|
| [Go](go) | gRPC | grpc-go |
| [Java](java) | REST | Java 17, Gson |
| [Python](python) | REST | Python 3.10 |
| [TypeScript](typescript) | REST | Node.js 20 |

They behave the same ([`docs/API.md`](../docs/API.md) §6). One [test](../internal/node/sdks_test.go) builds each package, installs it in an empty project, and gives it the same [cases](../api/contract). Nothing is published yet. New here? [Protect an endpoint in 15 minutes](../docs/GUIDE.md)
