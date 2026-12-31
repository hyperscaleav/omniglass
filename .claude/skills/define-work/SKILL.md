---
name: define-work
description: "Use when drafting a body of work for architect approval before a feature loop: an Epic (multi-slice) or Feature (single slice) issue in the standard approvable shape (outcome, user flow, scope, thin cuts, out of scope, surfaces, acceptance, proposed sub-issues, planned PR count, open decisions). The definition half of the feature-loops contract (ADR-0074); no sub-issues and no branch until the architect approves."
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

- **Title** names the part of the product (component, system, outpost, event rule, alarm), says
  what it does, and says the result. Few pronouns, no code names, no wordplay. The rules are in
  [titles and user flows](../contribute/references/titles-and-flows.md#titles).

  | Vague | Clear |
  | --- | --- |
  | a role on a location or a system now reaches everything in it | a role on a location covers every system and component in that location |
  | editing a rule no longer rewrites or refuses the parts you left alone | the event rule form keeps the fire and clear criteria you didn't edit |
- **Outcome** is two or three plain sentences at a 6th-grade reading level, no backticks: what
  changes for people and why it matters. It is the first thing in the body.
- **User flow** comes right after it, so the architect can approve the design by reading the top.
- **Fold the support.** Sections 3 to 10 stay short bullets. Long material (surface lists,
  design notes, measurements, link lists) goes inside `<details><summary>...</summary>` under
  its section, so the definition reads top to bottom in a minute.
- **No video.** A definition describes work not yet built; the story video belongs to the PR
  that builds it.

## The shape (every section, in this order)

1. **Outcome.** Two or three plain sentences, user-observable, leading the body (see above).
2. **User flow.** A numbered list: a person does this, then this, and the result is this. One act
   per line, product nouns, at most about eight steps, written before anything is built. Add a
   small Mermaid flowchart when the path splits; for a decision with no screen, follow the data or
   the request. It sits under Outcome (inside `### Goal` in a feature issue). Detail and an example:
   [user flows](../contribute/references/titles-and-flows.md#user-flows).
3. **Scope.** What ships, in prose or short bullets. Name the seam and the primitive it
   builds or consumes (primitive-first).
4. **Thin cuts.** The deliberate simplifications, stated up front so approval covers them.
5. **Out of scope.** What a reasonable reader might assume is included but is not, each
   with its home (an issue, a sibling epic, or "later, unfiled").
6. **Surfaces touched.** API routes, CLI commands, console pages, schema elements,
   docs pages; and the authorization surface (the permission checked, the scope injected).
7. **Acceptance behaviors.** The tests that must exist and pass, phrased as behaviors
   ("a viewer cannot X", "a re-run changes nothing"), not implementation.
8. **Proposed sub-issues.** The slice breakdown with conventional-commit prefixes. These
   are proposals; the loop creates them only after approval.
9. **Planned PR count.** Default **one** rollup PR (ADR-0074). More than one is the
   exception and must be justified here, never improvised mid-loop.
10. **Decisions left open.** The forks the architect may want to rule on now; anything
   unresolved here is outside what approval covers.

## House rules for the draft

- Prose-first, portfolio-quality, no em dashes, head-noun-last naming
  that matches the glossary (`internal/vocab/terms.yaml`).
- `area:*` labels for every subsystem touched; kind of work is the Issue Type, never a
  label. A Feature also takes exactly one `tier:*` and one `risk:*`
  ([the ticket contract](../contribute/references/labels.md#the-ticket-contract)); an Epic is
  never dispatched.
- Add `applied-monitoring` when the Applied Monitoring course needs or teaches the work. A
  release is a milestone, never a label.
- Cite pages of the architecture of record by link; treat unverified prose claims about
  built behavior with suspicion and prefer code or generated artifacts as sources.
- Generate-first: if the work would hand-write a fact the code can generate, the
  definition says how it will be generated instead.

## After posting

Put the definition on the project board in Backlog, Priority left for the architect:

```bash
scripts/board.sh add <n>
```

It goes in with no milestone: it is not decided until the architect approves it. Once approved it
is decided, so it moves to `Todo` and takes its release's milestone, which `/run-feature-loop`
sets before it builds if nobody has
([Todo, Backlog and releases](../contribute/references/labels.md#todo-backlog-and-releases)).

Then state plainly that the issue awaits the architect's approval comment and the release it
goes on, and stop. When the approval lands, `/run-feature-loop` takes over.

The board moves only through `scripts/board.sh`, never through a hand-typed field or option
id ([the board](../contribute/references/labels.md#the-board)). Where the
script cannot run (no `gh`, or a token without the `project` scope; it says which), name the
missed move in your report rather than dropping it.
