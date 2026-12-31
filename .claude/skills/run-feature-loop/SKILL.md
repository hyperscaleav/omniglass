---
name: run-feature-loop
description: "Use when an approved definition (an Epic or Feature issue in the /define-work shape, with the architect's approval comment) is ready to execute as a feature loop: creates the sub-issues, opens the integration branch, works each slice test-first through the per-slice gates, merges inward, and rolls the whole body of work up into one PR via /ship-slice. The executor half of the feature-loops contract (ADR-0074)."
---

# Run a feature loop

The executor procedure for the [feature loops contract](references/feature-loops.md).
The contract page is the authority on the lifecycle, decision authority, and limits; this
skill is the run-book. The loop never merges to `main`; merge is the architect's call.

## Preconditions (verify, do not assume)

1. The definition issue exists, is typed `Epic` (multi-slice) or `Feature` (single slice),
   and is written in the `/define-work` shape.
2. **The architect has approved it in a comment on the issue.** No approval comment, no
   loop: post nothing, branch nothing, ask instead. Approval covers what the definition
   states, not what it leaves open.
3. `origin/main` is fetched and the working tree is clean.
4. **The environment actually runs the gates.** Do not trust a "Docker unreachable"
   warning without trying `service docker start` (or `dockerd` directly) first. If the
   egress policy blocks Docker Hub's CDN, pull required images through a mirror and retag
   (`docker pull mirror.gcr.io/library/postgres:18 && docker tag ... postgres:18`; same
   for `testcontainers/ryuk`). A gate that cannot run locally is named in the ship-review
   with CI as the stated proof, never silently skipped.

## Setup

1. **Put the definition on its release.** If it has no milestone, ask the architect which
   release it is on, then set it before any sub-issue exists
   (`gh issue edit <definition> --repo hyperscaleav/omniglass --milestone v0.<m>.0`;
   [Todo, Backlog and releases](../contribute/references/labels.md#todo-backlog-and-releases)).
   With nobody to ask, never guess: build with no release, leave the sub-issues in Backlog
   until each one starts, and name the missing release in the ship-review.
2. **Create the sub-issues** under the definition, one per slice: conventional-commit
   prefix in the title (`feat:`/`fix:`/`docs:`/`chore:`/...), the matching native Issue
   Type (`Task`/`Bug`/`Feature`), the `area:*` labels, one `tier:*` and one `risk:*`, a short
   body with scope and acceptance, linked as GitHub sub-issues of the parent. The breakdown must
   add up to the approved definition and no more. Each is decided already, so each goes on the
   project board in Todo (`scripts/board.sh set <n> Todo`) on the definition's release
   (`gh issue edit <n> --repo hyperscaleav/omniglass --milestone <its milestone>`). Then the
   definition moves to In Progress (`scripts/board.sh set <definition> "In Progress"`).
3. **Open the integration branch** from `origin/main`, named `<type>/<short-name>` for the
   eventual rollup PR title, in a worktree under `.claude/worktrees/` when working locally.
4. Order the queue by dependency, then by risk (the slice most likely to invalidate the
   plan runs first).

## Per slice

1. Start the slice on the board: `scripts/board.sh set <sub-issue> "In Progress"`. Then
   branch a cascade branch `<type>/<short-name>--<slice>` off the integration branch, or
   work serial commits directly on the integration branch when slices run one at a time
   (either way every commit references its sub-issue, `(#NNN)`).
2. Build test-first: the failing test, then the code, committing each green increment.
3. **Gate hygiene:** each gate is its own invocation from the repo root, `&&`-chained to
   the commit; never fold gates into a compound line with `;` (a wrong-cwd `go test`
   prints FAIL while the commit proceeds; this shipped twice in the pilot before the rule
   existed). A page converted from `.md` to `.mdx` is scanned for brace or angle tokens
   outside code spans before the build (in MDX they compile to JSX and fail at render
   with an opaque ReferenceError).
4. Gates before the slice merges inward, every one green:
   - `make test-short` (and the full affected packages fresh where the slice touches the
     DB path);
   - the docs lint suite (`go test ./internal/docslint/ -count=1`);
   - the docs that teach the slice, in the same slice (docs-with-everything does not wait
     for the rollup), describing only what is built (ADR-3115), and any ADR as **a new file**
     in its fragment directory (`docs/src/content/decisions/`), never an append to a shared
     page, so slices merging inward never conflict on the log;
   - the slice's demo, in the same slice: a tape under `scripts/demo/` for the CLI or API
     behavior it adds, a walkthrough script for a console flow, each recorded green with
     `make demo ID=<id>` (`n/a` with a reason for a test-only or docs-only slice);
   - an `/adversarial-review` pass over the slice diff, findings fixed or refuted with
     evidence.
5. Merge inward and **close the sub-issue** with the commit named in the closing comment.
   The sub-issue list is the status; closing it moves its board item to Done (GitHub's
   built-in workflow), so update nothing else.

The board moves only through `scripts/board.sh` and never touches Priority
([the board](../contribute/references/labels.md#the-board)). Where the
script cannot run (no `gh`, or a token without the `project` scope; it says which), the
missed moves go in the ship-review rather than being dropped.

## Stopping

Stop the loop and surface to the architect (do not improvise past these):

- a fork the definition left open that later slices depend on;
- a gate that stays red after honest attempts (never bypass; `--no-verify` still requires
  explicit approval);
- scope growth beyond the approved definition (new scope goes back through `/define-work`);
- an invariant touch (authz layers, migration rules, audit contract) the definition did
  not name.

A fork that can wait goes to the ship-review's "Decisions I need from you" line instead.

## Rollup

1. When the queue is empty, run `/ship-slice` over the **whole integration diff** against
   `main`: fresh full `make test` with output pasted, `make gen` drift, the em-dash
   scan, docs-with-everything across every slice, screenshots for any operator
   surface, and the story: one video for the whole rollup, recorded locally
   (`make story ID=<id>`) and published into the PR body once the PR opens
   (`make story-publish PR=<n> ID=<id>`). Fix reds on the integration branch.
2. Open **one PR** from the integration branch to `main`, titled `<type>: <what someone can now do>` in plain words,
   body in the `/ship-slice` house shape (plain summary, story, Needs you, Risk, ship-review folded), `closes #<definition>`.
3. After the PR opens: review-response fixes within the approved scope may be pushed
   without fresh approval; anything beyond goes back through Define. The loop ends when
   the architect merges or closes the PR.
