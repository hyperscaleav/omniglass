---
name: sweep-bugs
description: "Use when asked to work through the open bugs in a batch (\"sweep the bugs\", \"pick 10 bugs and open PRs\", \"triage all and work them\"): triage every open bug against main and the open PRs first, close or bucket each with the architect's approval, put the blocked ones' decisions on one page, then fix the buildable ones in parallel cloud sessions, one PR each, verified before it is called ready. Reuses /file-bug, /ship-slice and the agent PR workflow; holds what earlier sweeps learned."
---

# Sweep the bugs

A sweep is triage first, then a batch of fixes run in parallel. Most of a sweep's time goes to
triage and coordination, not the fixes, so do them in that order and do not start a builder
until triage is done. Nothing merges here: the architect approves and queues every PR.

## 1. Triage, nothing built

List the open bugs (`type:Bug`, newest first, with their `tier:` and `risk:` labels). For each:

- **Does it still happen on `main`?** Read the code the issue names at today's `main`, and run
  its repro or test where that is cheap. A bug already fixed by a later PR, or one that does not
  reproduce, goes on the close list with the PR or the check that shows it.
- **Is someone already on it?** Search the open PRs' bodies for `#N`, and list the remote
  `claude/` and `fix/` branches. An open PR that covers it means leave it. An unopened branch
  with a finished fix means ask whether to merge `main` into it and open it, not rebuild it.
- **Same cause as another?** Bugs with one root cause become one PR that closes both.
- **Duplicate?** Close it as a duplicate of the older one, with the reason.
- **Missing labels?** Add the `tier:` and `risk:` it needs (labels: [the taxonomy](../contribute/references/labels.md)).

Then put each open bug in one bucket:

| Bucket | Means |
|---|---|
| Build now | Clear scope, `tier:mid` or below, `risk:low` |
| Needs a decision | The issue leaves a design choice open ("pick one", two readings of the rule) |
| Needs a perf machine | A fix you can only prove on a measured run |
| Senior or high-risk | `tier:sr`, or `risk:high` (authz, scope, secrets, a migration, a delete) |
| Unclear | You cannot say what done looks like |

Bring the architect the close list and the buckets, through the option prompt, before any
builder starts. Closing an issue needs approval of that close: post a one-line reason on each,
then close it (`completed`, `not_planned` or `duplicate`). The bugs the architect picks to build
are decided: move each to `Todo` and set its milestone
([Todo, Backlog and releases](../contribute/references/labels.md#todo-backlog-and-releases)).
One not picked stays where it is.

## 2. Decisions on one page

Do not launch a builder on a bug that needs a decision: two earlier sweeps lost builder runs
that way. Write each blocked bug's options (what each does, its cost, the one you recommend)
on one page and ask the architect to pick. A picked option becomes the bug's acceptance:
**edit the issue's acceptance criteria to the ruling before the builder starts**, or the
reviewer will hold the PR to the old wording and agent-fix may try to undo the ruling
([why](references/ci-and-review.md#write-the-ruling-into-the-issue)). Bugs whose decision
also needs another bug, a perf machine or a larger design stay out of the sweep.

## 3. Builders in cloud sessions

Each buildable bug, or shared-cause group, gets its own cloud session (`create_session` with
the repo as its source, the default model for builders unless the ticket is `tier:sr` or
touches authz). A cloud session can build the app, run tests against a real Postgres, run a
lab, take screenshots and record a story, on 4 cores, one lab at a time. Run several sessions
at once, but not so many that their pushes swamp CI: a wave of about 5, the next started as
PRs open.

Keep an on-prem worker for what a cloud session cannot do: perf runs, the scale soak, and
anything on a private network.

Each builder's brief carries:

- the issue number and its acceptance, and the ruling if there was one;
- **check the bug still happens on `main` first, and stop and report if it does not**;
- test first: a regression test that fails on `main` and passes with the fix;
- **do not hold the PR for the full Go suite**, which takes about an hour on a cloud machine: run
  the packages the change touches, the whole web suite for a console change, and
  `make test-short`; open the PR, let CI run the rest, and say in the body which ran where;
- the repo's own gates: [`/ship-slice`](../ship-slice/SKILL.md) before the PR, a story for a visible change, live
  screenshots for a UI change, the docs the change moves;
- open the PR by pushing a `claude/` branch and dispatching `agent-open-pr.yml` ([PRs from a session](../contribute/references/agents-in-ci.md#prs-from-a-session)), never
  `gh pr create`;
- **stop and report** instead of guessing when the fix needs a design choice the issue does
  not settle, or when it would delete or rewrite something it did not create;
- for a PR that closes several issues, a line near the top of the body saying the sweep
  grouped them on purpose, with a `Closes #N` for each: the reviewer otherwise reads each
  issue's out-of-scope line and flags the others' fixes as unrelated;
- **after the first fix push, act only on a blocking finding**: the coordinator decides about the
  advisories. Each extra round costs a full CI run and another review;
- a builder cannot message the session that started it, so it ends with a short report and stops;
- check the folder and the branch before every commit and push, and run
  `go test ./internal/build/ -run Gofmt` before pushing a merge;
- the cloud build notes below.

Cloud build notes:

- To check or record a PR that already exists, download CI's build for its head with
  `make fetch-build PR=<n>` instead of building (#3960).
- To build its own change behind a proxy that checks secure connections, a builder names the
  machine's trusted certificate file: `EXTRA_CA_CERT=<file> make story ID=<id>` (every target
  that builds the image takes it, #3962).
- `shot.mjs` needs `pnpm install` in `web/` and a browser (the drive-console skill's Get a
  browser section). Pass the sign-in steps, or the capture is the sign-in page.
- `scripts/board.sh` fails in a cloud session. The coordinator moves the issues on the board.
- A cloud session can push branches but not the PR's evidence ref, so `make story-publish`
  fails there. The builder records the story, pushes it on its own branch
  `claude/story-pr-<n>` (`git add -f web/e2e/stories/<id>.yaml web/e2e/stories/out/<id>/`, with
  `walkthrough.json` in it),
  writes `story: none (pending: ...)` in the body meanwhile, and reports the branch and story
  id. The coordinator publishes it (section 4).

## 4. Verify before calling a PR ready

A builder's "it passes" or "looks right" is not evidence. For each PR, before telling the
architect it is ready:

- read every screenshot and the story's stills yourself. For a story a cloud builder pushed on
  `claude/story-pr-<n>`, read its stills there, then publish it from a machine that can push
  the evidence ref: check out the story yaml and its `out/<id>/` from that branch and run
  `bash web/e2e/story.sh publish <n> <id>`, then drop the body's `story: none (pending ...)`
  line. Read the whole page in the stills, not only the part that changed: the same fault is often
  one section up;
- rerun the regression test, and the package tests it touches, on the PR head;
- confirm [`/ship-slice`](../ship-slice/SKILL.md) ran and its review is the body, with `Closes #N` only for issues it
  really fixes;
- read the agent-review result on the current head. A real advisory is fixed in the same PR;
  one that contradicts a ruling gets a reply pointing at the issue.

[The CI and review lessons](references/ci-and-review.md) cover the failures that look like a
broken PR but are not.

## 5. The merge gate

Before the architect queues anything, try the ready PRs together: in a throwaway worktree on
today's `main`, merge each PR's head one after another, skip and note any that conflicts, then
build and run the web suite on the result. Do it again if `main` takes a large change before they
are queued. It finds the PRs that will drop out of the queue, and any that break only together.
Give the architect the order to queue them in: first the ones that merged together, in the order
you merged them, then each one you skipped, with the PR it waits for. Once that PR lands, merge
`main` into the skipped one and say it is ready to approve.

Check the migrations again just before they are queued: each must be dated after the newest one on
`main`, and two waiting PRs with migrations go in by date. After a merge that changes access code,
run the access comparison again on the PRs still waiting.

Tell the architect which PRs are ready (review says Ship on the current head, checks green,
no open advisory) and watch the queue. Never merge, enqueue or approve. When a queued PR drops
out on a conflict with another sweep PR, merge `main` into it (no rebase), rerun what the
conflict touched, push, and say that the push cleared its approval.

After the merges, remove the worktrees, and log the sweep: what closed, what merged, what was
left and why, and what to file next ([`/file-bug`](../file-bug/SKILL.md) for each new defect found on the way).
