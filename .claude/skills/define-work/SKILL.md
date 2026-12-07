---
name: define-work
description: "Use when drafting a body of work for architect approval before a feature loop: an Epic (multi-slice) or Feature (single slice) issue in the standard approvable shape (outcome, scope, thin cuts, out of scope, surfaces, acceptance, proposed sub-issues, planned PR count, open decisions). The definition half of the feature-loops contract (ADR-0074); no sub-issues and no branch until the architect approves."
---

# Define a body of work

Drafts the prose definition the architect approves once, so the loop that follows runs
without conversational touchpoints. The definition is a GitHub issue; approval is the
architect's comment on it. Until that comment exists: no sub-issues, no branch, no code.

## Choose the container

- **Epic**: several slices that ship together as one rollup PR (native Issue Type `Epic`,
  title `epic: <what people can do when it is done>`).
- **Feature**: one slice, possibly with sub-issues for its parts (Issue Type `Feature`,
  title `feat: <what someone will be able to do>`).

Same shape either way; an epic is just the plural case. If the work is a single small
slice with no sub-structure, skip this skill and file a normal feature issue per the
[slice workflow](../ship-slice/references/slice-workflow.md).

## Readable first (#3360)

The architect approves from the top of the issue, so the top is written for a newcomer, the
same rule as a PR body ([ship-slice](../ship-slice/SKILL.md#the-pr-title-and-body)):

- **Title** in plain words, saying what someone will be able to do. No code names (tables,
  packages, protocols, internal jobs), no wordplay. `feat: write a rule once, then turn it on for
  any product, device or system`, not `feat: a rule is written once in a catalog and bound where
  it applies`.
- **Outcome** is two or three plain sentences at a 6th-grade reading level, no backticks: what
  changes for people and why it matters. It is the first thing in the body.
- **Fold the support.** Sections 2 to 9 stay short bullets. Long material (surface lists,
  design notes, measurements, link lists) goes inside `<details><summary>...</summary>` under
  its section, so the definition reads top to bottom in a minute.
- **No video.** A definition describes work not yet built; the story video belongs to the PR
  that builds it.

## The shape (every section, in this order)

1. **Outcome.** Two or three plain sentences, user-observable, leading the body (see above).
2. **Scope.** What ships, in prose or short bullets. Name the seam and the primitive it
   builds or consumes (primitive-first).
3. **Thin cuts.** The deliberate simplifications, stated up front so approval covers them.
4. **Out of scope.** What a reasonable reader might assume is included but is not, each
   with its home (an issue, a sibling epic, or "later, unfiled").
5. **Surfaces touched.** API routes, CLI commands, console pages, schema elements,
   docs pages; and the authorization surface (the permission checked, the scope injected).
6. **Acceptance behaviors.** The tests that must exist and pass, phrased as behaviors
   ("a viewer cannot X", "a re-run changes nothing"), not implementation.
7. **Proposed sub-issues.** The slice breakdown with conventional-commit prefixes. These
   are proposals; the loop creates them only after approval.
8. **Planned PR count.** Default **one** rollup PR (ADR-0074). More than one is the
   exception and must be justified here, never improvised mid-loop.
9. **Decisions left open.** The forks the architect may want to rule on now; anything
   unresolved here is outside what approval covers.

## House rules for the draft

- Prose-first, portfolio-quality, no em dashes, head-noun-last naming
  that matches the glossary (`internal/vocab/terms.yaml`).
- `area:*` labels for every subsystem touched; kind of work is the Issue Type, never a
  label.
- Cite pages of the architecture of record by link; treat unverified prose claims about
  built behavior with suspicion and prefer code or generated artifacts as sources.
- Generate-first: if the work would hand-write a fact the code can generate, the
  definition says how it will be generated instead.

## After posting

Put the definition on the project board in Backlog, Priority left for the architect:

```bash
scripts/board.sh add <n>
```

Then state plainly that the issue awaits the architect's approval comment, and stop. When the
approval lands, `/run-feature-loop` takes over.

The board moves only through `scripts/board.sh`, never through a hand-typed field or option
id ([the board](../contribute/references/labels.md#the-board)). Where the
script cannot run (no `gh`, or a token without the `project` scope; it says which), name the
missed move in your report rather than dropping it.
