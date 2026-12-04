---
title: "Each ADR is its own page, and the decision log is a generated index"
date: 2026-12-04
status: Accepted
summary: "Each decision file under `docs/src/content/decisions/` renders as its own page, `/architecture/decisions/adr-NNNN/` (ADR-NNNN.2 at `adr-NNNN-2/`), and the decision log page is an index table generated from the files. The splice that assembled the log into one page goes. An ADR is cited by its page, so a reworded title breaks no link; the number stays the issue number"
refs: [3118, 3115, 1095]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [decision log](/developer/architecture/decisions/), [docs with everything](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/docs-with-everything.md#the-decision-log-is-one-file-per-entry)
- **Decision:** (#3118, amending [ADR-0162](/developer/architecture/decisions/adr-0162/).)
  1. **One page per ADR.** A decision file renders at `/architecture/decisions/adr-NNNN/`, a suffixed
     ADR-NNNN.2 at `adr-NNNN-2/` (a dash for the dot, so a page path is one plain segment), inside the
     docs shell: searched, themed, with its title, summary, date and status at the head. The pages stay
     out of the sidebar; the log's index is the way in.
  2. **The log page is a generated index.** Its table (ID, date, status, decision) is rendered from the
     files by a component, so a decision cannot be missing from it, and `internal/docslint` fails a row
     or an entry written into the page by hand.
  3. **The splice goes.** The directives that spliced the index and the entries into one page, their
     remark plugin, the loader that keyed the page's cache on the fragment files, and their pre- and
     post-build checks are deleted. The files keep their line-grammar frontmatter, read by one parser
     in the docs build and one in `internal/docslint`.
  4. **Cite an ADR by its number.** A link is the ADR's page, not a slug of its current title, so
     rewording a title breaks no link. A post-build check fails any link into the log that lands on no
     built page, including an anchor of the old one-page log. The index page still sends such an
     anchor, arriving from outside, on to its page.
  5. **Numbering is unchanged.** An ADR keeps the number of the issue it was decided under
     ([ADR-1108](/developer/architecture/decisions/adr-1108/)); a plain sequence would bring back the merge
     conflicts that numbering by issue ended, as parallel PRs claimed the same next number.
     `make adr-renumber` rewrites page links for the rare suffix clash.
  6. **A behavior rule is folded, not recorded.** An ADR stays a decision when it records a reversal,
     a tradeoff a reader would question, a divergence or a policy. One that only states how a behavior
     works is folded into the page that owns it: the page states the rule, inline citations of the ADR
     leave the page's prose, and the ADR's status reads `Folded into` that page. Its file and page stay
     as history, listed apart under the index.
- **Context:** With the build log gone ([ADR-3115](/developer/architecture/decisions/adr-3115/)), the decision log
  was the splice's one consumer: a single page of every decision, its links tied to a slug of each title,
  so a reworded title silently broke them until a build check named each one. A page per ADR is what a
  reader links to and searches for, and it needs none of that machinery.
