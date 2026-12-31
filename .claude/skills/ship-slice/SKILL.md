---
name: ship-slice
description: Use when a vertical-slice PR is built and about to be proposed for merge. Runs the pre-ship validation (fresh make test, make gen drift check, em-dash scan, a reviewer pass, the docs-with-everything check, the story video every PR carries) and writes the PR body in the house shape: a plain-words title, two to four plain sentences, the story video, Needs you, Risk, and the ship-review folded under details. Invoke at PR-ready, before asking for approval; re-run after addressing review findings.
---

# Ship a slice

A slice is shippable only after a fixed validation pass, presented as a PR the architect
understands in under a minute: a plain title, a few plain sentences, one short story video, and
the full **ship-review** folded away for whoever wants it. This skill is the gate between "code green" and "request
merge." It does not merge; it produces the approval artifact.

## When

- A vertical-slice PR is built, committed, and pushed.
- Before asking the architect to merge.
- Again after addressing review findings.

## Pre-ship checklist (run it, do not assume)

Each is a gate; a red one blocks the ship. Start with `make preflight`: it runs gates 1 and 2
the way the required checks do, plus the docs build and the migration check, and fails a branch
that commits the agents' own config. Then work through the list for what it cannot see.

1. **Tests, fresh.** `go test -count=1 ./...` (no cache). Never trust a cached pass or a
   subagent's "it's green": the integration and e2e tiers must actually execute, and `-short`
   or a cache hides the DB-backed behavior. Note *which* behaviors passed, not just `ok`.
2. **API-first drift.** `make gen`, then `git diff --exit-code` on the generated artifacts. A
   non-empty diff means the committed spec or clients drifted from the Go; commit the regen.
3. **House style.** No em dashes in any changed file (grep the diff; scan the commit messages
   and the PR body).
4. **Docs with everything and decisions.** The teaching docs ship in this PR, and every page
   describes only what is built (ADR-3115): a capability the slice ships is written into its page
   as fact, a `Limits today` bullet the slice lifts is deleted, and a limit it leaves that a reader
   would hit is a `Limits today` bullet linking its issue. If the build diverges from what a page
   says, the page is corrected **and** a [decision-log](/developer/architecture/decisions/) entry (an ADR)
   lands in the same PR, as its own file via `/record-decision`. Never append to `decisions.mdx`:
   its index is generated from the files, and one file per entry is what keeps two PRs from
   conflicting (#1095). A
   page that still states a lifted limit, or a plan as fact, is a red gate.
   Beyond status, **every operator surface the diff moves takes its guide in the same PR**. Grep
   the diff and walk the surfaces, mapping each to its home in the section of whoever does the
   task (User Guide, Admin Guide, Deployment Guide, Developer Guide), and a changed concept to its
   Core Concepts page. A surface that moved while its guide did not is a red gate:
   - a new or changed **API route / Huma op** (`internal/api`, `api/openapi.*`) to the API
     design page (`developer/architecture/api.md`) and the Developer Guide's API page
     (`developer/integration/api.md`);
   - a new or changed **CLI command** to the CLI guide (`developer/integration/cli.md`),
     **including a generated command**: if `make gen` touched
     `internal/cli/api_gen.go`, the CLI guide is in scope (this is how the password and profile
     commands shipped undocumented);
   - a changed **console surface** (`web/src`) to its User Guide or Admin Guide page
     (`user-guide/` or `admin-guide/`) plus the live screenshots (item 9).

   Mechanically, run the docs lint suite; it must be green:
   `go test ./internal/docslint/ ./internal/cli/ -run 'TestVocabulary|TestDecisionsFormat|TestLogsStayFragments|TestDocsOnlyNameRealCommands|TestBuiltOnly|TestLabels' -count=1`.
   Then sweep the pages the slice touches for `Limits today` bullets, `not yet`, `soon` and
   `deferred` and confirm none of them describes what the slice just built; a limit the slice
   lifted that still reads as a limit is a red gate. And if the slice
   renames or retires an identifier, the `internal/docslint` denylist entry and the docs sweep
   land in the same PR (the rename ripple, like `/storage-schema-change`'s gateway ripple).
5. **The neighbor check.** A slice that flips a behavior greps the docs for the claim it
   falsified, not just its own page: search the whole docs tree for the key nouns of the
   changed behavior and list the hits in the ship-review's Docs line. It also covers what the
   diff renamed or removed: list every UI label, user-facing term, flag, route or identifier
   the diff added, renamed or removed, and grep the whole docs tree for each old and new
   spelling (a lint catches a label that a docs page quotes, not a term it teaches), listing
   the hits and how each was resolved. The two shipped
   lessons: the alarms-actions cycle-safety premise died on a health slice, and the vendors
   guide died on the products slice; in both, a neighboring page kept teaching the falsified
   claim because only the slice's own page was updated.
6. **Dev seed.** If the slice adds a new operator entity (a Storage Gateway create plus a surface
   for it), it adds example rows for that entity to the world the lab seeds (the corporate scenario's
   manifest, or the training scene under `internal/lab/scenario/scenes/`), so `make lab` comes up
   populated and nobody hand-creates locations, users, or grants to exercise the feature. The seed
   stays idempotent: a re-run of `make lab` changes nothing. `n/a` when the
   slice adds no new entity. This is the dev-only simulated world, never the boot seed
   (`internal/seed`, ship-with reference data that also runs in production).
7. **Review.** A reviewer pass over the diff (`/adversarial-review` for loop-built slices and
   any diff wanting the anti-pattern sweep; `code-review` or `cavecrew-reviewer` otherwise),
   findings addressed. Add a `security-review` lens if the slice touches authz, secrets, the
   edge, or an invariant. Verify behavior to the outcome line, not just call sites.
   Once the PR is ready, the `agent-review` check
   ([agents in CI](../contribute/references/agents-in-ci.md#review-on-every-pr))
   is its verdict; its findings are addressed like any other.
8. **Scope honesty.** Every thin cut is documented; every deferral is a filed issue.
9. **Evidence in the PR.** Paste the *actual* fresh test output (the tail of `make test`, plus
   web tests if touched) into the PR body's folded details, not a "they pass" claim. For any operator-facing
   change, include **screenshots driven live** (e.g. against `make lab`). Capture them headless
   with `node web/e2e/shot.mjs <url> <out.png> [--token <og-token>] [--click <sel>]...
   [--select "<sel>||<value>"]...` (bundled chromium, writes to the host FS, drives interactive
   states like an open menu or a chosen option). **Decide how to host them with a check,
   not a guess: run `gh image check-token` first.**

   If it passes, host them with the `gh image` extension (`node web/e2e/shot.mjs ... &&
   gh image <out.png>` prints the markdown to paste). It works by extracting a logged-in
   browser's session cookie, which exists only on a workstation you browse GitHub from.

   **If the check fails, commit the evidence under `.github/screenshots/<n>/`** and embed it by
   **immutable commit SHA**
   (`https://raw.githubusercontent.com/<owner>/<repo>/<sha>/.github/screenshots/<n>/<file>.png`),
   so the link survives the branch being deleted on squash-merge. A PR no longer re-renders the
   existing docs shots (main recaptures them after a merge, #2561, and a guard fails a PR that
   edits one), so the docs renders are not the PR's evidence. This is the normal path on any
   headless or remote machine: an unattended run, a worker VM, a container, CI. Do not treat
   a failed check as a blocker and do not skip the screenshots. Every file under
   `.github/screenshots/` stays in git history permanently, so keep it to what the PR needs.

   Do not set `GH_SESSION_TOKEN` on an unattended machine to work around this. A
   `user_session` cookie is a full-account credential rather than a scoped token, it rotates
   and expires, so it fails silently mid-run, and committed screenshots are versioned and
   reviewable where uploaded attachments are neither.

   **Docs screenshots are a generated resource, in two renders.** The images embedded *on
   the docs pages* are declared in each page's `screenshots` sidecar (`docs/src/content/shots/`) and captured by
   `make docs-shots` from the real console, never hand-added; each capture writes the CLEAN
   shot (`docs/public/screenshots/`, every region live) and its masked BASELINE twin
   (`docs/screenshots/baseline/`), and `make docs-shots-check` recaptures and diffs the
   baselines at zero tolerance, the visual sibling of the `make gen` drift check. **Main runs it,
   not the PR (#2561):** after a merge the `recapture` job recaptures both sets and opens one
   "docs: recapture the docs screenshots" PR, so a slice does **not** re-run `make docs-shots`
   or touch an existing shot. Adding a new shot is a sidecar entry plus a
   `::screenshot{#id}` directive in the prose, not a code change. **PR bodies, comments, and
   issues embed the clean renders, never the baselines** (a masked strip teaches nothing);
   the baselines exist only for the gate.
10. **A story video, for every PR** (#3360). One short video, at most 90 seconds (`STORY_MAX_SECONDS`; a docs walkthrough may run up to 120, `MAX_SECONDS`), that tells a
   reviewer what the PR does: open where a person would start, do the thing, land on the result.
   It shows the console, the CLI, or both in one recording (a `cli` step types a command into a
   terminal panel over the page and shows what it printed). It is recorded where the work was done
   (your machine, or an agent's own run, #3369), never by a CI job of its own, and it plays at
   the top of the PR body.
   - **Write it** as `web/e2e/stories/<id>.yaml` (gitignored; name it after the PR's topic). It is
     the walkthrough format (the header of `web/e2e/walkthroughlib.mjs`): `setup` for what the
     scene needs off camera, then steps of `goto`, `click`, `type`, `select`, `press`, `wait` and
     `cli: { run, shows }`, a plain caption on each. Captions are the story's narration: short,
     plain, in the order a person would think it ("Open the rule", "Bind it to one more product",
     "The new product now raises the alarm"). End on the payoff, a `wait` or a `cli` whose
     `shows` is the result. Each caption stays up long enough to read (about 15 characters a
     second, at least 2.5 seconds, more for what a `cli` step printed; `readMs` in
     `walkthroughlib.mjs`), so a longer caption means a longer video: keep them short.
   - **Record it:** `make story ID=<id>` (Docker only) records it on a throwaway lab to
     `web/e2e/stories/out/<id>/`. It builds and runs only its own `omniglass:dev-<build id>` image and
     never re-tags the shared `omniglass:dev` (nor does any make target that runs a lab; only the bare `make` does). A story is a test: a step whose result never shows, a command
     that fails, or a recording over the budget fails it. Read its stills with `/assess-ui`
     before publishing; the agent cannot watch video.
   - **Publish it** once the PR is open: `make story-publish PR=<n> ID=<id>` commits the
     recording and its script to the PR's evidence ref (`refs/walkthroughs/pr-<n>`, never the
     branch) and writes the clip into the body between the clip markers. Where `gh image
     check-token` passes (a workstation signed in to GitHub in a browser), it also uploads the
     video, and the body plays it inline with pause and scrub controls; elsewhere the body shows
     the looping animated preview, linked to the full video. GitHub plays no other video inline. Edit the body around the markers freely; a re-publish replaces only
     the block. Re-record and re-publish when a later push changes what the story shows.
   - **None, only with a reason:** a test-only, docs-only or internal change with nothing a person
     can see writes `story: none (<reason>)` on a line of its own where the clip goes. A change to
     CLI, API or console behavior always has a story.

   The `pr-body` check (`node web/e2e/story.mjs lint`, run it locally with
   `PR_BODY="$(cat body.md)"`, and add `PR_TITLE="<title>"` to check the title too) fails a body with no clip and no `story: none (<reason>)`, so the
   verdict cannot be `ready` without it. The tapes under `scripts/demo/` and the walkthroughs under
   `web/e2e/walkthroughs/` still record locally with `make demo ID=<id>` (the docs embed
   walkthroughs); nothing records them in CI.

11. **Audit coverage.** Every privileged **mutation** and every **auth event** the slice adds
   writes an `audit_log` row: a fleet or IAM mutation through `writeAuditRes` **in the same
   transaction** as the change (a committed change without its audit row is a red gate), and an
   auth event (login, logout, a denied sign-in) through `WriteAuthEvent` on the read/no-tx path.
   Grep the diff for new gateway writes and new handlers; each names an actor (and, under
   impersonation, carries the real actor via the request context). A new privileged write with no
   audit row, or an auth event that is silently unlogged, is a red gate. Reads are not audited
   (except secret decrypts, which always are).
12. **Generate first.** Scan the diff for hand-written artifacts that restate a fact the code
   already knows: a table of routes, columns, env vars, or seeded rows; a copied schema; an
   asset a generator could emit. Each is either replaced by a generated render in this PR or
   has a filed issue named in the ship-review's Docs line. Hand-written narrative is fine;
   hand-written facts are the drift class the 2026-07-30 audit proved out.
13. **A changed perf baseline says why.** A diff that adds or changes a file under
   `internal/labfootprint/baseline/` carries a `Baseline:` line in the PR body naming why the
   numbers moved (a deliberate cost, a measured improvement, a new host, a resized scenario) and
   where it was generated (a test VM, 8 cores and 16 GiB, for every rung; ADR-1787). A baseline is generated by `make perf-baseline`, never edited by hand, and a moved
   baseline with no why line is a red gate: it is the one change that can quietly loosen the perf
   gate ([ADR-1640](/developer/architecture/decisions/adr-1640/)).
14. **A changed query shows its cost** (#3707). A diff that changes a query, an index or a migration
   is measured as the fleet grows: run `make query-cost PATHS=<part of the test's name>` and paste
   its table into the folded details, outside a code fence, with the plan it prints. Add the path to
   `internal/storage/query_cost_test.go` when it is not there
   ([how](../contribute/references/test-driven.md#measuring-what-a-path-asks-of-postgres)). Read the
   table before you paste it: a statement marked per item or as reading more each time, compile
   time, or many rows read for few returned is a finding to fix first. Where the cost cannot matter (a path that runs once, a
   migration on a table that stays small), write `query-cost: none (<reason>)` on a line of its own,
   outside a fence. The `query-cost` check fails a body with neither.

## The PR: title and body

**Title.** `<type>: <what someone can now do, or what is fixed>`, in plain words a newcomer
reads at a glance. Name the part of the product (component, system, outpost, event rule, alarm),
say what it does, and say the result. Few pronouns, no code names, no wordplay. The `pr-body`
check refuses "thing", "things", "something" and "stuff". The rules are in
[titles and user flows](../contribute/references/titles-and-flows.md#titles).

| Vague | Clear |
| --- | --- |
| a role on a location or a system now reaches everything in it | a role on a location covers every system and component in that location |
| editing a rule no longer rewrites or refuses the parts you left alone | the event rule form keeps the fire and clear criteria you didn't edit |

Say what changed for the person, not how the code changed. Before and after, from real PRs:

| Before | After |
|---|---|
| feat: a rule is written once in a catalog and bound where it applies | feat: write an event rule once, then turn the event rule on for any product, component or system |
| fix: the NATS callbacks bound their database calls, so a dead database cannot pin a subscription | fix: a lost database no longer freezes outpost check-ins |
| fix: the settlement sweep's database calls are bounded, so a shutdown cannot hang | fix: the server shuts down cleanly even when the database is gone |
| test: the calc fold kept-hours proof runs at fixed instants and counts from the right midnight | test: fix a time test that failed near midnight |
| test: the state bench waits for its JetStream cluster before warmup | test: the speed test waits for its message bus to be ready |
| feat!: templates are standards: system, component and location templates retire | feat!: one kind of template: build a system by picking a product for each slot |
| feat!: several servers share one bus, lease their singleton jobs in Postgres, and ack telemetry after the commit | feat!: run several servers side by side without doing the same job twice |
| feat: the fictional lab catalog ships only with the lab, as local rows | feat: made-up demo brands show up only in the lab, not in real installs |

**Body.** The template (`.github/pull_request_template.md`) is the shape; the `pr-body` check
holds it. A reviewer sees, in order:

1. **Two to four plain sentences** (at most 80 words): what changed, for whom, and why it
   matters. The first two say exactly what the PR changes and for whom. Write for a newcomer at a
   6th-grade reading level: short words, short sentences, no code names, no backticks. Explain; do
   not be clever.
2. **The story video** (item 10), or `story: none (<reason>)`.
3. **Needs you:** the decision you need, or "nothing". **Risk:** one line, how risky and how
   reversible.
4. `Closes #N`, each on its own line. A PR that builds a feature with a
   [user flow](../contribute/references/titles-and-flows.md#the-top-of-a-pr) also links it:
   `**User flow:** in #N`.
5. **Everything else folded** under `<details><summary>Details for reviewers</summary>`: the
   ship-review below as short markdown bullets (never a fenced block, which renders as a wall of
   monospace), the pasted test output, screenshots, links. At most 16 lines show before the fold.

An example, the whole visible part:

```
When the database stops answering, outposts used to wait on the server forever.
Now the server gives up after 10 seconds and tells the outpost to try again.
Nothing changes when the database is healthy.

<!-- omniglass-demo-clip -->
<!-- /omniglass-demo-clip -->

story: none (a server-side timeout with nothing to see)

**Needs you:** nothing
**Risk:** low, easy to undo

Closes #3325
```

## The ship-review (folded in the body, and in chat)

The checklist's results, as short bullets inside the details fold. Keep each to a line; link,
do not restate.

```
- Verdict: ready | ready-pending-your-call
- Scope: in <bullets>; thin cut <what and why>; deferred <#issue refs>
- Surfaces: API <ops> / CLI <commands, generated> / UI <view>
- Proof: make test green, N packages (tail below); behaviors <the RED->GREEN that matter>;
  make gen clean
- Screenshots: <inline, for any UI surface | n/a>
- Query cost: <the paths measured and what moved (table below) | none and why | n/a>
- Dev seed: <rows added | n/a>
- Docs: <pages; lint green; neighbor-check hits and how resolved; ADR-#### if diverged>
- Review: <findings and how addressed; agent-review verdict; security note if authz/secrets>
- Decisions I made: <judgment calls, your veto window>
- Diff: N files, ~M LOC
```

`ready` is not available while a gate is red: a body the `pr-body` check fails (no story and no
`story: none (<reason>)`, or `none` for a change to CLI, API or console behavior) ships as neither
`ready` nor `ready-pending-your-call` until it passes.

The lines the architect reads first are the summary, the story, **Needs you** and **Risk**.
Approval means squash-merge; a redirect adjusts the slice.

## When the PR opens

Move each issue the PR closes to In Review on the project board:

```bash
scripts/board.sh set <M> "In Review"
```

A session the dispatcher launched (the harness sets `AGENT_ROLE`) leaves this move out: the
script changes nothing there, prints one line saying the dispatcher moves the ticket after its
gate, and exits 0. The dispatcher moves a ticket to AI Review only while the board still says
In Progress, so a session that moved its own ticket to In Review would strand it with no
reviewer verdict. Run the call anyway; it is safe in both places.

Until the board has an "In Review" status the script lands it on In Progress with one warning;
that is expected, not a failure. The board's own "Pull request linked to issue" workflow makes
the same move as the PR opens; the call is the backstop, and writing a status the item already
has changes nothing. Never set Done by hand: with "Auto-close issue" on, Done closes the issue,
and merging closes it anyway, which moves it to Done. The script never touches Priority, which is the architect's
([the board](../contribute/references/labels.md#the-board)). Where it cannot
run (no `gh`, or a token without the `project` scope; it says which), say so in the ship-review.

## After approval

Squash-merge (the conventional-commit PR title drives the release), remove the worktree, then
`logwork`.
