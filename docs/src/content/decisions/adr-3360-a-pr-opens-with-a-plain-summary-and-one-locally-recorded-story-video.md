---
title: "A PR opens with a plain summary and one locally recorded story video; CI demo recording retires"
date: 2026-12-07
status: Accepted
summary: "A PR body opens with two to four plain sentences, then one story video (recorded on the author's machine with `make story`, published with `make story-publish`) or `story: none (<reason>)`, then Needs you and Risk lines, with everything else folded under details; the `pr-body` check enforces it. The `run:demo` label, the demo tag lint, the demo comment and the nightly freshness run retire. Supersedes ADR-1180 and amends ADR-1132"
refs: [3360, 1180, 1132, 149]
---

- **Date:** 2026-12-07 | **Status:** Accepted | **Pages:** [demos](/contributing/demos/), [labels](/contributing/labels/), [slice workflow](/contributing/slice-workflow/), [release and CI](/contributing/release-ci/), [docs with everything](/contributing/docs-with-everything/), [titles and user flows](/contributing/titles-and-flows/)
- **Decision:** (#3360, superseding [ADR-1180](/developer/architecture/decisions/adr-1180/) and amending [ADR-1132](/developer/architecture/decisions/adr-1132/).)
  1. **One body shape.** A PR title reads `<type>: <what someone can now do, or what is fixed>` in
     plain words, with no code names. The body opens with two to four plain sentences (at most 80
     words, no backticked names, a 6th-grade reading level), then one story video or
     `story: none (<reason>)`, then `**Needs you:**` and `**Risk:**` lines and `Closes #N`, with
     everything else (the ship-review, test output, screenshots) folded under
     `<details><summary>Details for reviewers</summary>`. At most 16 lines show before the fold.
     The `pr-body` workflow (`node web/e2e/story.mjs lint`) fails a body that breaks it; Dependabot's
     and release-please's PRs are skipped, and a merge queue entry passes without reading a body.
  2. **The story is recorded locally.** The author writes `web/e2e/stories/<id>.yaml` (gitignored,
     the walkthrough format plus a `cli` step that types a command into a terminal panel over the
     page), records it with `make story ID=<id>` on a throwaway lab (Docker only), and publishes it
     with `make story-publish PR=<n> ID=<id>`, which commits the recording and script to the PR's
     evidence ref and splices the clip between the existing clip markers. Nothing records in CI.
     An agent-built PR writes `story: none (agent-built; the story is recorded before merge)`.
  3. **CI demo recording retires.** The `run:demo` label (and `run:walkthrough`), `demo.yml`,
     `demo-tag.yml`, the `demo: <id>` tag, the demo PR comment, and the nightly freshness run are
     removed, with `walkthrough-pr.mjs`'s tag, select, comment and stage modes. The tapes and
     walkthroughs stay and record locally with `make demo`; docs pages still embed walkthroughs;
     marketing captures are unchanged.
  4. **Issues read the same way.** Every issue form's Goal (an epic's Outcome) opens with two or
     three plain sentences with no code names, titles are plain words, and long output folds under
     `<details>` inside its section; the five `### ` headings of the ticket contract
     ([ADR-1602](/developer/architecture/decisions/adr-1602/)) are unchanged. Only a bug that
     reproduces on screen carries a video: `make story-publish N=<issue>` publishes a repro story
     to the issue's own evidence ref, and the prune reads PRs and issues alike.
  5. **Readable pace, playable where possible.** Each caption holds for its reading time (about
     15 characters a second, at least 2.5 seconds, plus a skim of a `cli` step's output), so a
     story's ceiling is 90 seconds (docs walkthroughs keep 60). Where `gh image` can upload (a
     workstation signed in to GitHub in a browser), publish embeds the video GitHub plays inline
     with pause and scrub controls; GitHub's page plays no other video inline, so elsewhere the
     clip is the looping preview, linked to the full video.
  6. **Kept:** the per-PR evidence ref and its 30-day prune ([ADR-0149](/developer/architecture/decisions/adr-0149/)
     still stands), SHA-pinned links, jsDelivr for scrubbable video, and the clip markers.
- **Context:** The last ten PRs had bodies of 2K to 32K characters in three different shapes, so a
  reviewer could not tell where to look. Per-PR recording cost 5 to 72 runner-minutes: one PR tagged
  14 demos, ran 18 jobs for about 70 runner-minutes, and ran twice. The nightly freshness run used
  about 100 jobs and 540 runner-minutes a night and failed 14 nights in a row unattended, so it
  guarded nothing. A recording is cheap on the author's machine, which already holds the lab, and a
  reviewer needs one short video of the change, not a comment listing every demo. Rejected: keeping
  the tag and recording in CI with a smaller selection (the cost and the tag chore stay, and the
  video still has to be written), and dropping video for text (the clip is what a reviewer reads
  first).
- **Amended (#3369):** an agent-built PR records and publishes its own story in its run, the same
  `make story` and `make story-publish` a person runs. Its checkout already pushes with the run's
  token, so no separate trusted step is needed; `story.sh` builds the evidence commit in the
  checkout's own repository and pushes it through `origin`. The `story: none (agent-built ...)`
  line in point 2 is retired, and point 2's "Nothing records in CI" now reads: no CI job of
  its own records a story; an agent records its PR's story inside its build run.
- **Amended (#3996):** a docs walkthrough may now run up to 120 seconds, not the 60 that point 5
  names. A story's ceiling stays 90 seconds ([ADR-3996](/developer/architecture/decisions/adr-3996/)).
- **Amended (#4505, 2026-12-31):** titles and issues say which part of the product changes, so the
  architect can approve a design by reading the top. A PR or issue title names the product noun
  (component, system, outpost, event rule, alarm), says what it does and the result. The `pr-body`
  check also refuses a PR title with "thing", "things", "something" or "stuff"; the list stays short
  so a good title is never blocked, and the reviewer judges the rest as an advisory finding. The
  first two sentences of a PR say exactly what changes and for whom. A feature issue's Goal and an
  epic's Outcome hold a numbered user flow, written before the work is built, and the PR that builds
  it links to it. Bugs, chores and docs tickets need none. The rules live on one page,
  [titles and user flows](/contributing/titles-and-flows/). Rejected: a check that a title holds a
  glossary word (it would block good titles) and a check that fails an issue with no user flow.
