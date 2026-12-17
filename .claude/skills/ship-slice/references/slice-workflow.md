# Slice workflow

A feature is **one vertical slice**: a thin cut through the whole stack (schema to API to docs)
that delivers a user-observable outcome, not a horizontal layer. Each slice is one PR, built
through a fixed lifecycle so quality is a process, not a hope. When several related slices ship
as one approved body of work through an agent loop, the PR granularity changes (one rollup PR
per approved definition) while this lifecycle holds inside each slice: see
[feature loops](../../run-feature-loop/references/feature-loops.md) and
[ADR-0074](https://docs.omniglass.hyperscaleav.com/developer/architecture/decisions/adr-0074/).

## The lifecycle

| Stage | Practice | Gate |
|---|---|---|
| **Define** | a [feature issue](https://github.com/hyperscaleav/omniglass/issues/new/choose) under an epic: the outcome, the thin cut, the deferrals, the test plan, and the permission and scope it touches | **hard gate**: issue filed and scope approved before any branch |
| **Design** | read the capability's page, rebuilt or not yet (the docs are the spec); locate the seam; name the thin cut | the cut is explicit |
| **Branch** | a git worktree off `origin/main` under `.claude/worktrees/`, never a commit on `main`; a `PreToolUse` hook in `.claude/settings.json` enforces this by blocking `git commit`, `merge`, `rebase`, and `push` while on `main`, and any force push to `main` from any branch | only after Define is approved |
| **Build** | [test-first](../../contribute/references/test-driven.md): the failing test, then the feature, committing each increment. A slice cuts every entry point it touches, **API + CLI + UI**: the CLI command is generated from the OpenAPI (`make gen`); the UI view is built where the entity is live, or rendered as an honest stub where its backend does not exist yet | RED then GREEN; all three surfaces present (stub allowed) |
| **Document** | the teaching [docs ship with it](../../contribute/references/docs-with-everything.md): the **architecture** page (the model) and, when the slice ships or changes an operator surface, its **operator guide** under `/user-guide/` or `/admin-guide/` (the how-to); each page describing only what is built (a lifted `Limits today` bullet deleted), and a [decision-log](https://docs.omniglass.hyperscaleav.com/developer/architecture/decisions/) entry for any divergence | docs in the same PR; limits current; divergence logged |
| **Validate** | `make test` green (run fresh), `make gen` clean, no drift | green, fresh |
| **Story** | one short [story video](demos.md#a-prs-story) of the feature working, recorded locally (`make story`) and published into the PR body (`make story-publish`) | the clip, or `story: none (<reason>)` |
| **Review** | a reviewer pass over the diff, findings addressed; a security lens when it touches authz, secrets, the edge, or an invariant | findings cleared |
| **Ship** | the ship-review (below), then squash-merge through the [merge queue](../../contribute/references/release-ci.md#merging-through-the-queue) | architect approves |
| **Log** | record what shipped, the decisions, and the follow-ups | logged |

The first eight stages (Define through Review) are the [five doctrines](https://docs.omniglass.hyperscaleav.com/) in motion; the
last two (Ship and Log) are how the work becomes externally visible and approvable.

## What "validated" means

Not a vibe at each gate, a check:

- **The ticket is the contract, and a hard gate.** The issue states the outcome, the thin cut,
  the deferred items (each its own issue), and the authorization surface (the permission checked
  and the scope injected). **No worktree or branch is created until the issue exists and the
  architect has approved its scope,** so the boundary is agreed before any code, not discovered
  at review. The PreToolUse hook (`.claude/hooks/guard-main-branch.sh`) enforces the branch rule
  mechanically: `git commit`, `merge`, `rebase`, and `push` on `main`, and any force push
  targeting `main`, are blocked with a redirect message. The one carve-out is the [autopilot](../../autopilot/references/autopilot.md)
  ([ADR-0138](https://docs.omniglass.hyperscaleav.com/developer/architecture/decisions/adr-0138/)):
  a slice it scopes for itself files the marked definition and proceeds, and the architect's
  approval is paid at the PR instead; what it may self-scope is bounded on that page.
- **Tests are tiered and fresh.** Unit (pure, fast), integration (real Postgres via
  testcontainers, no mocking the database), and end-to-end (drive the entry point as the user).
  `make test` is the gate, run without a cache: a cached pass or a `-short` run hides the
  database-backed behavior, and a green claim is not evidence until the tier actually executed.
- **Docs ship with the feature.** The page that teaches the concept lands in the same PR, the
  architecture-of-record stays consistent, and any divergence is stated, never silent.
- **Pages describe what is built.** A slice writes what it ships into its page as fact, deletes any
  `Limits today` bullet it lifts, and records any divergence from what a page said in the
  [decision log](https://docs.omniglass.hyperscaleav.com/developer/architecture/decisions/), the ADR numbered by the slice's issue (a decision on issue
  #NNNN is ADR-NNNN). Each ADR is a new file of its own and renders as its own page, never an edit
  to the log page ([the decision log is one file per entry](../../contribute/references/docs-with-everything.md#the-decision-log-is-one-file-per-entry)).
  A plan written as fact is a drift bug.
- **The API cannot drift.** `make gen` regenerates the OpenAPI and the clients (the cobra CLI and the
  typed SPA client) from the Go; a non-empty diff fails the slice until committed.
- **Every entry point is covered.** A slice that adds or changes an operation surfaces it in all three
  entry points: the API route, the generated CLI command, and a UI view (live where the entity exists,
  an honest stub where its backend does not yet). Each is exercised as the user would drive it.
- **Every PR demos its feature.** A recording of the feature working rides the PR, so the
  architect watches it rather than reading a transcript: a terminal demo (a VHS tape) for CLI and
  API behavior, a walkthrough for a console flow, both when it has both. `n/a` takes a reason (a
  test-only or docs-only change). A demo is a test too: a command that fails or a result that never
  appears fails it. How to write and record either is [demos](demos.md).
- **A bug or flake fix ships its regression test.** The `regression-test` check fails a PR that closes a
  bug or flaky-test issue (label or Bug type) unless its diff adds or changes a test file (`*_test.go`, `*.test.ts(x)`,
  `*.spec.*`, or a file under `web/e2e/`), or its body carries a line of its own,
  `regression-test: none (<reason>)`, with a non-empty reason. The reviewer treats that reason as a claim
  to refute: a bug a test can reproduce is a blocking finding. The check only sees that a test changed,
  not that it would have caught the bug.
- **A changed query shows its cost.** The `query-cost` check fails a PR that changes a query, an index or a
  migration unless its body shows the table `make query-cost` prints, measured with 1,000 items or
  more, or carries a line of its own, `query-cost: none (<reason>)`. The check only sees that a table is
  there; the reviewer reads the query itself ([agents in CI](../../contribute/references/agents-in-ci.md#the-query-check)).
- **Review verifies behavior to the outcome,** not just the call site.

## The thin-cut discipline

A slice ships the smallest honest increment. A **thin cut** is a deliberate simplification (the
first auth slice did bearer tokens only, and resolved the owner scope to all); a **deferral** is
work moved to a later slice. Both are explicit: a thin cut is documented in the slice, a deferral
is a filed issue. The opposite, a silent gap, is the failure this discipline prevents.

## The ship-review (the approval artifact)

At PR-ready, the slice is presented as one **ship-review**, front-loaded so the architect approves
in seconds or redirects. The `/ship-slice` skill runs the pre-ship checklist and emits it:

```
SHIP REVIEW - <type>: <slice>   (PR #N, closes #M)

Outcome:   <one user-observable line>
Verdict:   ready | ready-pending-your-call

Scope:     in / thin cut / deferred (#issues)
Proof:     make test green (fresh, N packages); the load-bearing behaviors; tiers; make gen clean
Visual:    live screenshots for any operator-facing surface (the PR template's
           Visual confirmation section) | n/a (no UI surface)
Story:     the clip make story-publish writes into the PR body (console, CLI or both) |
           story: none (<reason>)
Docs:      what shipped; arch-of-record consistent or a divergence note
Status:    pages updated; Limits today bullets added/removed; ADR-#### if diverged
Review:    findings and how addressed; security note if relevant

Decisions I made (your veto window): the judgment calls that bound the design
Decisions I need from you:           open forks, or none

Diff / Risk: size, PR link; outward-facing? invariant-changing? reversible?
```

Approval means squash-merge (the conventional-commit PR title drives the release), through the
merge queue: the architect queues the green PR, the queue reruns the required checks on it on top
of the current `main`, and merges it when they pass. Nobody rebases or re-runs CI by hand, and a PR
that fails in the queue leaves it with `main` untouched
([Release and CI](../../contribute/references/release-ci.md#merging-through-the-queue)). A redirect
adjusts the slice. The two lines that matter most are **Decisions I need from you** and **Risk**.

## Lessons held

- **Commit per increment.** A slice is built as a sequence of green commits, not one batch at the
  end. Work that is not committed is work that can be lost.
- **Verify fresh.** Re-run the database-backed tests before claiming green; do not trust a cache
  or a delegated agent's report.
- **Approve at the boundary.** Scope is agreed at the ticket and again at the ship-review, so a
  surprise never lands in `main`.
