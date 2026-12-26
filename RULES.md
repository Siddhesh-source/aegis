# Rules

Binding for everyone who changes this repository, people and tools alike. **Checked** rules fail CI. **Reviewed** rules block a merge.

## 1. Scope

1. The [specification](docs/DISTRIBUTED_RATE_LIMITER_V1.md) is the scope. All of it is v1. Nothing is dropped, postponed or weakened without a decision that the owner approved.
2. Work on one ticket of [`PHASE.md`](PHASE.md) at a time, in order. Write other ideas into an issue.
3. No placeholder counts as finished: no stub, no mock integration, no feature that is off because it does not work.

## 2. Correctness

1. Check and count happen in one atomic step at the backend. Never read, decide in Go, and write.
2. Shared decisions use the clock of the backend. Never `time.Now()`.
3. Stored numbers are whole. Round so that a caller gets less, never more.
4. Every loosened bound is written in [`CONSISTENCY.md`](docs/CONSISTENCY.md) **before** the code is merged.
5. Atomic is not consistent. Never call Redis strongly consistent, or an approximate algorithm exact.
6. A strict policy refuses when it is unsure.
7. A call that may have counted is repeated only with a request ID.
8. A used-up quota and a failure never share a reason.

## 3. Code

1. Standard library first. A new dependency needs a decision: what for, what else was tried, who maintains it.
2. An interface needs two real implementations. No `utils`, `common` or `helpers` package. Packages are named after what they are about.
3. Everything has a limit: queues, pools, caches, goroutines, repetitions, request sizes. Every call to a network has a deadline.
4. No panic on input. Errors carry context and are handled once.
5. Comments say why. Names say what.
6. Keys, addresses, tokens and descriptor values appear in no log, metric label, trace or error text.

## 4. Tests

1. A fix starts with a test that fails.
2. Every safety rule has a guard: remove the rule, and a named test fails.
3. Backends are real, in containers. No stand-in for Redis or PostgreSQL.
4. A missing service fails the test in CI. It never skips.
5. No `sleep` to wait for something. Wait for the condition, or use a controlled clock.
6. A flaky test is a bug and is fixed first. Never retried until green.
7. Random tests print their seed.

## 5. Benchmarks and claims

1. **Checked:** a ticket is Done only if every target has a result that meets it.
2. A target is committed before it is measured. It never moves to meet a result.
3. At least three runs. All are published, also the bad ones.
4. Load arrives on a schedule. Latency counts from the scheduled moment.
5. Every performance run also checks the bound. Fast and wrong is failed.
6. More than 10% worse than the accepted result blocks the merge.
7. A number in any text links to its result file. **No link, no number.** Targets are called targets.
8. Never turn a benchmark in memory into a claim about the service. Never call a simulated region a region.
9. A miss is published as a miss.

## 6. Git

1. **Checked:** [Conventional Commits](https://www.conventionalcommits.org): `type(scope): summary`. Types: `feat`, `fix`, `perf`, `refactor`, `test`, `docs`, `build`, `ci`, `chore`, `revert`. The summary starts lowercase, has no full stop, and the line has at most 72 characters. `!` or `BREAKING CHANGE:` marks a break.
2. **Checked:** no attribution to AI tools, in commits or pull requests: no `Co-Authored-By` for a tool, no "Generated with".
3. One logical change for each commit. A summary that needs "and" is two commits. A refactoring comes before the feature, in a commit of its own. Every commit builds and passes its tests. **Checked:** a commit adds at most 200 lines, without generated files and results. The body says why.
4. **Checked:** branches are `type/issue-short-name`, for example `feat/2-gcra-script`, and the pull request names that issue.
5. **Checked:** `main` changes only by pull request with green CI, and every pull request is squashed into one commit there. A branch may have as many commits as the work needs; they stay readable in the pull request. CI runs on pull requests only: a branch must be up to date with `main` before the merge, so running it again on `main` would repeat the same check. No force push to `main`.
6. Every pull request is one piece of work, reviewed in under an hour: best below 200 changed lines. **Checked:** at most 400, added and removed, without generated files and results. Larger work comes as several, each complete: a refactoring first, then thin slices. It closes a ticket only when the ticket is done.
7. A ticket has a branch of its own, `ticket/6-control-plane`. Slices are pull requests into it, squashed. Work that needs an unmerged slice is stacked: its pull request goes into that slice. **Checked:** then it has a line `Stacked on #number`. Merge from the bottom, and rebase the next one onto the ticket branch. Work outside a ticket, up to 400 lines, goes into `main` directly.
8. CI runs when it decides something. Every pull request gets the quick rules. The tests, guards, linter and scans run once, on the pull request into `main`: that is the last one of a ticket. **Checked:** it may be large, because each of its commits was a slice. Until then, run the affected tests, the linter and new guards on your machine, and say so in the pull request. A change of documents or results alone runs no tests.
9. No secrets, no `.env`, no personal paths.
10. Nothing on AWS may cost money ([D-014](docs/DECISIONS.md)). Creating anything there needs the owner's approval.

## 7. Documents

1. A change of behaviour changes its document in the same pull request.
2. **Checked:** links work.
3. Decisions are added, never rewritten.
4. Short sentences, active voice, plain words. Mermaid for diagrams.
5. Never invent a result, a user or a reference.

## 8. Releases

1. Semantic versions. Before `v1.0.0` there are only pre-releases, marked as such.
2. `v1.0.0` needs every box of the release gate (specification §17) with evidence.
3. "Production-ready" is not written anywhere before that, and afterwards only with the measured conditions.
