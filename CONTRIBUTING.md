# Contributing

Read [`RULES.md`](RULES.md) first. It is short, and CI enforces part of it.

1. Find or open an issue. Work follows the tickets in [`PHASE.md`](PHASE.md).
2. Branch from `main`: `type/issue-short-name`, for example `fix/31-clock-rollback`.
3. Write the failing test, then the change.
4. Run `make verify`. You need Go (version in `go.mod`) and golangci-lint 2.16. Later tickets also need Docker.
5. Open a pull request, with as many commits as you need. Keep it below 400 changed lines; larger work is several, into the branch of its ticket ([rules](RULES.md) §6). It is squashed when merged: its title becomes the one commit on `main`, so it follows Conventional Commits too: `fix(gcra): keep the time when the clock goes back`.

A change of scope, target or guarantee starts as a *Proposal* issue.
