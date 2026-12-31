# Working in omniglass

Open observability and control plane for AV/IT fleets, and a learning tool for monitoring
itself. Single Go binary (run modes: server, outpost, migrate), BYO PostgreSQL. The
architecture of record is the docs site under [docs/](docs/) (published at
docs.omniglass.hyperscaleav.com), read top to bottom from fundamentals to advanced (#3145):
Getting Started, Core Concepts (the architecture of record for each concept), User Guide, Admin
Guide, Deployment Guide, Developer Guide (with Architecture, the internals and the decision log)
and Reference (generated). Read [the model in one pass](docs/src/content/docs/getting-started/the-model.md)
before non-trivial changes.

This repo is **public from the first commit** and built **one vertical slice per PR**.
Treat every change as portfolio-quality and externally visible.

## The five doctrines

1. **API first.** The Go API (Huma structs) is the source of truth; OpenAPI 3.1 is
   generated from it, and the typed SPA client, the cobra CLI, and the YAML JSONSchema are
   generated from that (`make gen`). Routes are AIP-style with `:verb` custom methods; the
   read side is the **views** BFF. [.claude/skills/contribute/references/api-first.md](.claude/skills/contribute/references/api-first.md).
2. **Test first.** Build the test before the feature. A behavior change is incomplete
   without a test that failed before it and passes after; a bug fix starts with a
   failing regression test. Full loop: [.claude/skills/contribute/references/test-driven.md](.claude/skills/contribute/references/test-driven.md).
3. **Docs with everything.** A feature is not done until the docs that teach it ship in
   the same PR, and **a page describes only what is built** (ADR-3115): no status badge, no design
   fence, no plan written as if built; a current limit a reader would hit is a `Limits today` bullet
   linking its issue, deleted by the slice that lifts it. Log any divergence from a page in the
   [decision log](docs/src/content/docs/developer/architecture/decisions.mdx). Each ADR (and each
   adversarial-review anti-pattern) is **its own file** in a fragment directory
   (`docs/src/content/decisions/`), never an append to a shared page, so PRs never conflict on
   them; an ADR takes the number of the issue it was decided under, renders as its own page
   (`/architecture/decisions/adr-NNNN/`), and is cited by that page. There is no build log: the
   release notes carry what shipped. [.claude/skills/contribute/references/docs-with-everything.md](.claude/skills/contribute/references/docs-with-everything.md).
4. **Functional and pedagogical.** Omniglass is both a tool and a learning tool. Operator
   surfaces should also teach the concept they operate on, interactively, against real or
   simulated data. The teaching lives in hints, docs and learning surfaces, never as prose in the
   flow of an operator page (see words on screen, under House style). [.claude/skills/contribute/references/learning-tool.md](.claude/skills/contribute/references/learning-tool.md).
5. **Primitive first.** Build the reusable primitive, then consume it. Do not inline a
   one-off where a primitive belongs (the expression engine, the `ViewResult` contract, the
   Storage Gateway, the cascade, the timer). [.claude/skills/contribute/references/primitive-first.md](.claude/skills/contribute/references/primitive-first.md).

The UI is SolidJS + daisyUI 5 on Tailwind (Kobalte for interactive primitives), a generated
typed client over the `ViewResult` renderer contract; learning surfaces render the real engine,
not static diagrams.
[.claude/skills/assess-ui/references/design-system.md](.claude/skills/assess-ui/references/design-system.md). Authorization is
two layers, both in the app: a `<resource>:<action>` permission checked on **every** route,
and ABAC **scope** injected by the Storage Gateway on **every** applicable query. These are
invariants, not conventions; see [identity and access](docs/src/content/docs/concepts/access/identity-access.mdx) and [storage](docs/src/content/docs/developer/architecture/storage.md).

## Generate first

Anywhere a fact can be generated from code, generate it; hand-write only narrative. A
hand-written artifact that restates a fact the code already knows (a table of routes,
columns, env vars, or seeded rows; a copied schema; an asset a generator could emit) is
drift waiting to happen; the repo's generated artifacts are the only ones that have never
drifted. Such an artifact is either replaced by a generated render in the same PR or has a
filed issue; `/ship-slice` checks this.

## Design for testability

Small, single-purpose functions, each with a full set of tests. Prefer pure functions:
output depends only on inputs. Push I/O, clock, randomness, and network to the edges (a
Storage Gateway is the only DB path; outbound effects go through the outbox / worker) so
the pure core is most of the code and unit-testable without infrastructure. If a unit is
hard to test, logic and I/O are tangled; split them.

## Test tiers

- **Unit:** pure logic, fast, no I/O.
- **Integration:** real Postgres, no mocking the database. Use `testcontainers-go` so
  each run gets an ephemeral instance on a random port (never bind a fixed host port).
- **End-to-end:** drive each entry point as the user would (API, CLI, UI), asserting the
  user-observable outcome, not internals.

No mocking the system under test. No tests-within-tests. `make test` is the gate: green
before commit and before merge. Validate locally; do not lean on CI.

**Capability-wrapping carve-out.** When a unit wraps an environment-risky capability (raw
sockets, ICMP, privileged syscalls, an external protocol), a fake-based unit test is
necessary but not sufficient. A fake-green seam is a legitimate checkpoint commit, but the
real-implementation integration test closes the increment and is an absolute gate before
any merge. The environment risk is the point of the primitive.

## Workflow

PR-only. Branch from `origin/main`, do the work in a git worktree under
`.claude/worktrees/` (gitignored), push, open a PR. Never commit to `main`. A body of
work executed as a feature loop rolls its slices up into one PR per approved definition
instead of one per slice ([.claude/skills/run-feature-loop/references/feature-loops.md](.claude/skills/run-feature-loop/references/feature-loops.md), ADR-0074).
A scheduled autopilot session ships one thin slice per day unattended, with PR review as
its approval gate ([.claude/skills/autopilot/references/autopilot.md](.claude/skills/autopilot/references/autopilot.md), ADR-0138).

```bash
git fetch origin main
git worktree add .claude/worktrees/<type>+<short-name> -b <type>/<short-name> origin/main
cd .claude/worktrees/<type>+<short-name>
```

- Branch prefix and PR title use the conventional-commit type (`feat`, `fix`, `docs`,
  `ci`, `chore`, `refactor`, `test`, `perf`). PR title is `<type>: <description>`; CI
  enforces it and the release notes list it.
- Squash-merge, through the merge queue: the architect queues a green PR and the queue reruns
  the required checks on top of `main` before it merges
  ([release CI](.claude/skills/contribute/references/release-ci.md#merging-through-the-queue)).
  Releases are cut from `main` by merging release-please's release PR; the PR titles' types set
  the version. No release branches and no backports: a fix ships in the next release.
- Validate locally: `make test-short` to iterate, `make test` before the PR.
- No `--no-verify` without explicit approval.

The full lifecycle (define, build test-first, document, validate, review, ship-review) and the
approval contract are [.claude/skills/ship-slice/references/slice-workflow.md](.claude/skills/ship-slice/references/slice-workflow.md).

**Every slice runs `/ship-slice` before its PR is proposed for merge: a required gate, not
optional.** Build to PR-ready, then run `/ship-slice`; its emitted ship-review becomes the PR
body and runs the pre-ship checks (fresh `make test` with the output pasted, `make gen` drift,
em-dash scan, docs-with-everything, and **live screenshots for any
operator-facing surface**). A UI PR with no screenshots, or any PR whose `/ship-slice` has not
been run, is not ready for review. Re-run it after addressing findings.

## Security findings

A security hole you find while working here is handled by one rule, for people and agents alike.
It comes before every step elsewhere that says to file, report or write up what you found. It
covers a hole in `main` or in a released version. A hole that exists only in a PR that has not
merged is a review finding: explain it there in full, so its author can fix it.

1. **Report:** file it in the project's private security tracker, which only maintainers and the
   sessions they give it to can reach. If nobody gave you its address, don't look for it: use the
   private report form ([SECURITY.md](SECURITY.md) has the link). Never put its details in a public
   issue, PR, commit or chat: an issue, a review comment, a PR body, a CI log and a run summary are
   all public. Elsewhere, say at most that a finding exists. If you can reach neither, say only
   that, and ask a maintainer for a private way to pass it on.
2. **Fix:** use a small PR of its own, with wording that doesn't reveal the hole.
3. **Advisory:** publish one only when a released version is affected and someone outside is
   running it.

## Tracking: issues, not TODOs

All work lives in GitHub issues under epics. A feature slice's scope goes in the ticket
first: **no branch until the issue exists and its scope is approved (a hard gate)**. Do not
keep a TODO doc in the tree and do not write a bare `// TODO`; reference an issue
(`// TODO(#123): ...`). If it is worth doing later, file the issue.

Kind of work is a native **Issue Type** (`Task`/`Bug`/`Feature`/`Epic`) and priority is a
field on the Project board, neither one a label. Labels are a fixed set: `area:<subsystem>`
(describes), `tier:{jr,mid,sr}` and `risk:{low,high}` (exactly one of each, read by the
dispatcher that launches agent sessions), and `run:<task>` (triggers CI, e.g. `run:preview`).
Any label that runs automation is `run:<task>`. A ticket's body is the five-section contract
the dispatcher launches on (`### Goal`, `### Spec`, `### Acceptance criteria` with checkboxes,
`### Out of scope`, `### Files likely touched`); the issue forms emit it, and the labels page
has the shape. The full taxonomy is
[.claude/skills/contribute/references/labels.md](.claude/skills/contribute/references/labels.md).

The Project board (org project #1, "Omniglass") is the live status of the work. Agents move
its Status only through `scripts/board.sh`, at the skills' fixed points (`add` to Backlog on
filing, `set` In Progress on starting, `set` In Review when the PR opens; Done is GitHub's,
on close), and never set Priority or the iteration: those are the architect's alone. See
[the board](.claude/skills/contribute/references/labels.md#the-board).

## House style

- **Plain words, everywhere (don't be a jerk to the reader).** Everything we write is read by a
  person: docs, code comments, commit messages, PR and issue titles and bodies, feature
  definitions, video titles and captions, error messages. Write at about a 6th-grade reading
  level: short sentences, common words, one idea at a time. In docs, PRs and issues, explain what a
  thing does and why it matters before how it works. No points for being clever: no wordplay, no jargon a newcomer would
  have to look up, no showing off. Docs pages follow the fuller rules in `/write-docs`.
- **Titles name the product, features start with a user flow.** A PR or issue title names the part of
  the product it changes (component, system, outpost, event rule, alarm), says what it does and the
  result. A feature issue or epic opens with a few plain sentences, then a numbered user flow,
  before anything is built. The rules and examples:
  [titles and user flows](.claude/skills/contribute/references/titles-and-flows.md).
- **Words on screen: name it, state it, stop.** The console does not explain itself in the flow. A
  heading names what is under it, a table cell is a value, and no sentence repeats down a column. An
  explanation goes in the `(i)` hint, once, or in the docs. Examples:
  [words on screen](.claude/skills/assess-ui/references/design-system.md#words-on-screen).
- No em dashes in written artifacts; use commas, colons, periods, or parentheses.
- Head-noun-last naming (`<qualifier>_<genus>`); match the [glossary](docs/src/content/docs/reference/glossary.md).
- Docs labels (#3145): a section is a directory and a group a subdirectory, labelled by its name in
  Title Case (`health-and-alarms` is Health and Alarms). A page's `title` is its sidebar label, a
  sentence-case noun phrase (no leading "The", "A" or "Your", no question, no `sidebar.label`); a
  catalog page is "<X> types"; a title appears once in a section; every section and group opens
  with a page titled "Overview". `TestLabels` enforces it.
- Any change that alters an operator-facing (UI) surface ships **live screenshots** in the PR
  body (driven against `make lab`, not mocked), per the PR template's Visual confirmation
  section. Host them with the `gh image` extension (`gh image <path>` auto-extracts the browser
  session cookie; `gh image check-token` verifies it), or commit under `.github/screenshots/` and
  embed by immutable commit SHA. No UI surface, write "n/a".

## Compatibility

Omniglass has tagged releases but **no production installs yet** (architect, 2026-11-29). The discipline below stands, so release notes stay honest and the habit is in place for the first install. Before changing a released API route, CLI command, schema element, or config key:

- Put a `!` after the type in the PR title, which is all the release notes read, and a `BREAKING CHANGE:` line in the PR text that says what changed and what to do. The `pr-body` check refuses the line without the `!`. Note the change in the docs page that documents the surface too.
- If a smooth upgrade path exists (a deprecation period, an alias, a forward migration), prefer it over a hard cut. Until a production install exists, a hard cut marked as breaking is fine where the path would cost real work.
- Migrations stay forward-only: never edit an applied migration; express every schema change as a new migration.
- **History is always kept**: a migration carries telemetry, events and the audit trail forward intact. Derived state (open alarms, streaks, caches) may be closed or rebuilt instead of carried, with the reason recorded where it closes.

A change is released once it ships in a tagged release.

## Migrations and seeding

Schema is managed with **dbmate**: pure-DDL migrations under `db/migrations/`, embedded into
the binary (`//go:embed`) and applied by the `migrate` run mode. Two rules matter most:
migrations **run exactly once** (dbmate keys on the timestamp version, not the contents), and
you **never edit an applied migration**, you add a new one. DDL is idempotent. The full
workflow (incl. the Postgres rename DO-block) is the `/storage-schema-change` skill.

Three buckets, never conflated:

- **Schema migrations** (`db/migrations/*.sql`, dbmate): pure DDL. No seed rows (a schema
  dump/squash silently drops them).
- **Boot seed phase** (idempotent upsert on every server start): ship-with reference data as
  embedded YAML, authoritative via `ON CONFLICT DO UPDATE`; operator rows untouched. Narrow
  carve-out: a table with no operator write path whose leftover rows are not inert may
  reconcile-and-delete instead (`choice_alternate`, ADR-0087, and `reserved_key`, #1447); see
  [storage](docs/src/content/docs/developer/architecture/storage.md) before extending it to another table.
- **One-time data backfills** (dbmate): transforming existing operator data, run once.

## Skills

Procedural workflows live under [.claude/skills/](.claude/skills/). Invoke with
`/skill-name` (ported and refined as the corresponding subsystems land):

- **`/contribute`** - the router for "I want to add a feature, request one, or report a bug": picks
  the path (`/file-bug`, `/define-work`, `/scope-protocol`, `/run-feature-loop`, or a single slice) and
  holds the gates between them (approved issue before a branch, dedupe first, never merge).
- **`/ship-slice`** - the pre-ship validation pass (fresh `make test`, `make gen` drift check,
  em-dash scan, a reviewer pass, docs-with-everything) and the ship-review report
  the architect approves from. Run at PR-ready.
- **`/autopilot`** - the unattended daily run (ADR-0138): reconcile the standing autopilot PRs,
  pick one thin slice (an in-progress loop, an approved definition, a priority bug, else a
  self-scoped cut), build it through the full gates, ship the PR, file everything found, report.
  PR review is the architect's gate; see [.claude/skills/autopilot/references/autopilot.md](.claude/skills/autopilot/references/autopilot.md).
- **`/assess-ui`** - the visual gate for any operator-surface change: plan against the design
  system and the sibling surfaces, capture the state matrix against the real console, grade the
  rubric on the actual captures, iterate to clean, land the evidence in the PR.
- **`/drive-console`** - driving the console with Playwright: starting a lab, signing in as the owner or a
  read-only person, the shared helper (`web/e2e/drive.mjs`: settle, error capture, segmented controls) and the
  traps. `/explore`, `/assess-ui` and the e2e specs use it.
- **`/file-bug`** - the capture discipline: dedupe, then the house issue shape (Issue Type,
  `area:*` labels, repro, evidence, found-during). Replaces bare TODOs and drive-by fixes.
- **`/storage-schema-change`** (ported) - how dbmate migrations work (run-once, never edited,
  idempotent, the PG rename DO-block), the three buckets, the Gateway ripple, and the
  testcontainer round-trip RED->GREEN.
- **`/canonical-datapoint`**, **`/add-collection-primitive`** - ported with the catalog and
  collection-engine slices.
- **`/docs-diagram`** - authoring docs diagrams in D2 (build-time inline SVG via astro-d2):
  the d2-binary prerequisite, the colors-live-in-CSS theming contract that tracks Starlight's
  light/dark toggle, the class to CSS-hook vocabulary, and the build/preview/verify loop.
- **`/scope-protocol`** - placing a new device protocol before any code: a driver on a carrier we
  already have, a capability that carrier gains (proven by a driver), or a new transport plus a
  generic driver; serial is gateway-only and push-to-us is ingress. Then dedupe and file it under
  the drivers epic with its sim and a failure that reads as its real cause.
- **`/sweep-bugs`** - working through the open bugs in a batch: triage every one against `main` and the open
  PRs first, close or bucket each with approval, put the blocked ones' decisions on one page, then fix the
  buildable ones in parallel cloud sessions, one verified PR each.
- **`/hunt-bugs`** - breaking the app on purpose, in waves: finders attack a fresh lab and prove each bug with a
  script, builders fix it through `/sweep-bugs`, and the finder then attacks the fix (#4163).
- **`/add-sim-component`** - simulating a product, test-first: place it (one package per wire API), seed its
  product and driver, write the Go family under `sim/component` (`spectest.Conform`, its own tests, the
  driver contract test), then `make gen`, a lab room and a live pass.

Reference skills auto-load by description when you touch the relevant code (not invoked by
name): **`solidjs`** for the `web/` SPA reactivity model (eager-DOM JSX, signals, stores,
`Show`/`For`, refs, `Portal`) and **`kobalte`** for the interactive-primitive patterns (the
portal-to-escape-overflow rule, the trigger-not-inside-a-label gotcha, hover and focus behavior).
