---
title: "The docs describe only what is built"
date: 2026-12-04
status: Accepted
summary: "A page describes what Omniglass does today. A plan lives in its GitHub issue, not on a page: the :::design fence, the Design, Partial, Built and Diverged status badges, the implementation status grid and the build log all retire. A limit of the current build a reader would hit is stated plainly, as a Limits today bullet that links its issue. The release notes carry what shipped"
refs: [3115, 3116, 3117, 2087, 434, 482]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [docs with everything](/contributing/docs-with-everything/#pages-describe-what-is-built), [architecture overview](/architecture/)
- **Decision:** (#3115, amending [ADR-2087](#adr-2087-the-rewritten-pages-are-the-architecture-of-record-the-architecture-pages-archive) and [ADR-2087.2](#adr-20872-the-docs-site-is-rebuilt-by-audience-the-old-pages-leave-as-their-section-lands).)
  1. **A page states what is built, in the present tense.** The premise that the pages describe the
     target model, with build state carried beside the prose, is retired. A reader never has to work
     out whether a sentence is real.
  2. **No design fence and no status badge.** A fence's plan is deleted from the page; its issue is
     where the plan is argued. A fence's statement of today's behavior moves into the prose. With no
     unbuilt prose left, a badge has nothing to grade: it was already derived from the fence count by
     the badge-fence lint (#482), so it, the lint, the fence's renderer and build check, and the
     implementation status grid go with the fences. `internal/docslint` now fails a page that carries
     either.
  3. **A current limit is a `Limits today` bullet.** Where the build falls short in a way an operator,
     admin, deployer or contributor would hit (a cap, a missing capability they would expect, a
     security caveat, a manual step), the page ends with a `Limits today` section, one bullet per
     limit, each linking the issue that tracks lifting it.
  4. **No build log.** One entry per merged PR repeated git history, the PR bodies and the release
     notes, and wrote a file in nearly every PR. The page and its fragment directory are deleted; the
     [GitHub releases](https://github.com/hyperscaleav/omniglass/releases) carry what shipped, and
     `/architecture/build-log/` redirects there.
- **Why:** The badge and the fence were a second system tracking the docs themselves, and it cost more
  to keep than it gave a reader: 130 fences across 46 pages, each already naming an issue, and a
  build-log entry per PR. An evaluator reading a page wants to know what works now; the roadmap is the
  epics.
- **Consequence:** The existence lints (routes, permissions, tables, make targets, env vars, paths) no
  longer have a fenced region to skip, so every sentence on a page is held to the code.
