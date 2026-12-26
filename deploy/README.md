# Deployment

| Folder | What |
|---|---|
| `docker/` | The image: static programs and nothing else, without root |
| `compose/` | Everything on one machine, to try it. Its secrets are public |
| `helm/seki/` | The chart for Kubernetes, and the alarms |
| `grafana/` | The dashboard |

`release.sh` builds a release; only the workflow publishes one. `verify.sh` checks one before you use it. How to run Seki: [`docs/OPERATIONS.md`](../docs/OPERATIONS.md).
