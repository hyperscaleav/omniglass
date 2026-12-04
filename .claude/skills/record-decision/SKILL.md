---
name: record-decision
description: "Use when recording an architecture decision (an ADR) in the decision log: numbers it by the issue it was decided under, writes it as its own file under docs/src/content/decisions/ with the index-row fields and the required Date/Status/Pages body, updates the pages the decision touches, appends any retired vocabulary to the internal/docslint denylist, and renumbers with make adr-renumber in the rare clash of two suffixed decisions on one issue. Invoke for every divergence note, reversal, or vocabulary retirement."
---

# Record a decision

Every reversal, settled open question, divergence from a page's present-tense design, and
vocabulary retirement gets one entry in the
[decision log](../../../docs/src/content/docs/developer/architecture/decisions.mdx), landed in the same PR
as the change it records. The log is append-only: entries are never edited away or deleted.

**Is it a decision?** Record an ADR for a reversal, a tradeoff a reader would question (name the
alternatives you rejected), a divergence of the build from a page, a policy, or a vocabulary
retirement. A rule that only states how a behavior works belongs on the page that owns the
behavior, not here (#3118): write it there in the present tense and record no ADR. Earlier
rule-only ADRs carry `status: "Folded into [<page>](/<path>/)"` and sit apart in the index.

**Each decision is its own file** under `docs/src/content/decisions/`, and the docs build
renders each as its own page, `/architecture/decisions/adr-NNNN/` (ADR-NNNN.2 at
`adr-NNNN-2/`). The log page holds no decisions: its index table is generated from the files
(`docs/src/lib/decisions.mjs`), so two PRs recording decisions add two files and never
conflict (#1095, #3118). Never write an entry or an index row into `decisions.mdx`;
`TestLogsStayFragments` fails it.

## Procedure

1. **Number it by its issue.** A decision takes the number of the issue it was decided under
   (#1108): a decision made while working issue #NNNN is ADR-NNNN. Issue numbers never
   collide, so there is nothing to check on main. The second decision on the same issue takes
   a suffix, ADR-NNNN.2, then ADR-NNNN.3. ADR-0001 to ADR-0163 are the closed legacy range,
   numbered in sequence before the rule; never add to it, and never number a new decision
   below 0164 (a decision on an older issue is filed under a new one).
2. **Write the file** `docs/src/content/decisions/adr-NNNN-<slug>.md` (the number zero-padded
   to four digits, so issue #987 is `adr-0987-...` and #12345 is `adr-12345-...`; a suffix
   is `adr-NNNN.2-<slug>.md`), the slug a short lowercase-hyphen form of the title:

   ```markdown
   ---
   title: "<the decision, one line, head-noun form>"
   date: YYYY-MM-DD
   status: Accepted
   summary: "<the index row's Decision cell: the decision in a sentence or two>"
   refs: [NNNN]
   ---

   - **Date:** YYYY-MM-DD | **Status:** Accepted | **Pages:** [page](/architecture/page/), ...
   - **Decision:** what was decided, in one or two lines.
   - **Context:** what forced it, and the why.
   ```

   `refs` must include the issue the number came from (other issue and PR numbers may follow).
   The frontmatter is the index row: `title` becomes the page title `ADR-NNNN: <title>`,
   `date`, `status` and `summary` its cells and the head of its page; the index lists the
   legacy range and the issue numbers in number order. Values are a double-quoted (JSON)
   string, a single-quoted string, or a bare word, and may carry inline markdown (code spans,
   links). The body's `Date`, `Status`,
   and `Pages` fields are required, and its `Date` must equal the frontmatter's. `Status` is
   one of `Proposed`, `Accepted`, `Resolved`, `Superseded`; a superseded entry stays in
   place, its `status` reading `Superseded by [ADR-MMMM](/architecture/decisions/adr-MMMM/)`.
   The body carries no headings of its own.

   **Cite a decision by its number**: its page is `/architecture/decisions/adr-NNNN/`, and a
   suffix takes a dash, `/architecture/decisions/adr-NNNN-2/`. A title can be reworded without
   breaking a link; the docs build fails a link to a page it did not build.
3. **Update the pages the decision touches.** Each page named in `Pages` carries the change
   inline: the page says what is true now, the log says why and when. A log entry with no
   page edit is half a decision. Amending an earlier decision edits that decision's own file
   (an `**Amended (#NNN):**` note), never a new copy.
4. **Retired an identifier?** Append a `BannedTerm` (pattern, replacement, origin
   `ADR-NNNN`) to the denylist in `internal/docslint/docslint.go` **in the same PR**, sweep
   the docs for the term, and re-run `go test ./internal/docslint/`. A retirement without
   its denylist entry is the drift class the lint exists to prevent.
5. **Finish with the lint.** `go test ./internal/docslint/ -run 'TestDecisionsFormat|TestLogsStayFragments' -count=1`
   must be green: the frontmatter fields present, the number among the refs, Date and Status
   in the body, one file per number, suffixes running from .2, no entry written into the page.
   `cd docs && pnpm build` renders its page and checks every link to it.

## When two PRs both add a second decision to one issue

Issue numbers cannot collide, but two PRs on one issue can each add its next suffix (both take
ADR-NNNN.2). The two files have different names, so git merges them without a conflict; the
decisions lint names both. On the branch whose decision lands second:

- **Before merging main**, the number means only your decision, so every reference moves:

  ```bash
  make adr-renumber FROM=NNNN.2 TO=NNNN.3
  ```

- **After merging main** (both files are in the tree), name your file; only the lines your
  branch's commits wrote (blamed to `origin/main..HEAD`, or not yet committed) are rewritten:

  ```bash
  make adr-renumber FROM=NNNN.2 TO=NNNN.3 FILE=adr-NNNN.2-<your-slug>.md
  ```

- **If both landed on main**, repair it on a fix branch, naming the later decision and setting
  SINCE to the commit before its PR landed:

  ```bash
  make adr-renumber FROM=NNNN.2 TO=NNNN.3 FILE=adr-NNNN.2-<later-slug>.md SINCE=<the commit before it landed>
  ```

The tool rewrites mentions and file names in the dot form (`ADR-NNNN.2`, `adr-NNNN.2-<slug>.md`)
and page links in the dashed one (`/architecture/decisions/adr-NNNN-2/`), and leaves the plain
`ADR-NNNN` and its page alone. Stage the
renamed file (`git add -A docs/src/content/decisions/`), review `git diff`, and run
`go test ./internal/docslint/ -run TestDecisionsFormat -count=1`. It rewrites every mention of the
number in the lines it touches, so write examples in prose with placeholders (`ADR-NNNN`), never a
real number.
