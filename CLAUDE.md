# Aegis

A distributed rate limiter in Go with Redis and PostgreSQL. Module: `github.com/Siddhesh-source/aegis`.

## Read first
1. [`RULES.md`](RULES.md): binding, all of it.
2. [`PHASE.md`](PHASE.md): the current ticket and its criteria.
3. [`docs/DISTRIBUTED_RATE_LIMITER_V1.md`](docs/DISTRIBUTED_RATE_LIMITER_V1.md): the specification. It wins over every other document.
4. For the task at hand: [`DESIGN`](docs/DESIGN.md), [`ALGORITHMS`](docs/ALGORITHMS.md), [`CONSISTENCY`](docs/CONSISTENCY.md), [`API`](docs/API.md), [`PROOF`](docs/PROOF.md), [`DECISIONS`](docs/DECISIONS.md).

If `CLAUDE.local.md` exists, it describes this machine.

## Working on a ticket
1. Name the criteria you are about to meet. Start with the riskiest.
2. Write the failing test, then the code, then the guard.
3. Run `make verify`.
4. Update `docs/TRACEABILITY.md` with links to evidence, `docs/DECISIONS.md` for choices, and any document whose behaviour changed.
5. Say what is missing. **Never** mark a row Proven or a ticket Done to make a check pass.

## Never
- Weaken, skip or delete a test, target or criterion to get green. Report the miss.
- Change `bench/targets.json` or the specification without the owner's approval.
- Write a number that was not measured, or a result file by hand.
- Add AI attribution to commits, pull requests or files.
- Push red, push to `main` directly, or force push.
- Publish packages, images or releases, or spend money, without the owner's approval.

## Commands
| Command | Does |
|---|---|
| `make verify` | Everything CI requires, except the scans |
| `make test` | Tests with the race detector. Needs Docker |
| `make guards` | Takes away each safety rule and expects a test to fail |
| `make check` | Documents, requirements, targets and results |
| `make run` | One node on `:8080` |

## Layout
`cmd/` programs · `internal/` packages, one for each concept · `api/` contracts · `sdk/` clients · `deploy/` images and charts · `test/` acceptance, chaos, load · `bench/` targets and results · `docs/` documents.
