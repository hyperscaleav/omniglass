---
name: write-docs
description: Use whenever writing, rewriting or editing any hand-written page of the omniglass docs site (docs/src/content/docs/), by a person or an agent, including the docs a slice ships with its feature. Holds the one voice every page shares (teach, start with why, from the reader's experience, plain words a person would say, systems not rooms), the shape and word budget per page type, the truth rules (verify every claim in code, describe only what is built, exact console labels), what a page keeps and never carries, the before-you-are-done checks, and the fact-extract, strip and fresh-write pipeline for rewriting an existing page. Not for generated Reference pages or ADR files.
---

# Write docs

Every hand-written page on the docs site speaks in one voice. This skill is that voice and the
checks that hold it. It is refined as the architect rules on real pages: a ruling becomes a line
here, dated, so the next page follows it without being told.

The goal of every page: **the least text that lets this reader understand and act.** Concise means
the fewest words that are still clear. It never means vague, clever or abstract.

The plain-language part of this voice is not only for docs pages. It covers everything we write:
code comments, commit messages, PR and issue titles and bodies, feature definitions, video titles
and captions, error messages (the house style in `CLAUDE.md`). Aim for a 6th-grade reading level:
short sentences, common words, one idea at a time. No points for being clever.

**Screens are the exception to teaching.** "Start with why" is for pages people sit down to read. On
the console, name the thing, state the value and stop: see
[words on screen](../assess-ui/references/design-system.md#words-on-screen).

## 1. The voice

**Write like a teacher. Start with why.** Before you say what something is or how to use it, say
why it exists: what problem it solves and why the reader should care. Then explain it the way you
would to a student: build from what they already know, one idea at a time, with a concrete
example, so they leave understanding the point rather than holding a list of terms. A section that
does not help the reader understand why or how does not belong on the page.

**Explain from the experience of the person using or running the system.** Lead with what they
see, then the mechanism.

> A professor teaching a class does not care that the switcher, the DSP and the control system are
> all fine if the projector lamp has gone out: for them, the system is broken. The opposite happens
> too. A backup device can fail and nobody using the system notices.

Not: "Health is reported for the whole system."

**Say it the way a person would.** Read every sentence aloud in your head. If a colleague would not
say it that way, rewrite it. Telegraphic phrasing is out.

| Not this | This |
|---|---|
| "The glossary defines each one in a line." | "If you forget what a term means later, the glossary has a short definition of each." |
| "These are the terms, in the order data travels." | "This page walks through them in the order data moves: from the devices you manage, to the readings collected from them, to the alarms those readings can trigger." |
| "The catalog ships seeded; an admin adds rows beside it." | "Omniglass ships the common entries. Admins add the vendors, products and drivers they actually run." |
| "The program comes as a plain archive." | "The `omniglass` application is a single program you download." (Name what the reader gets, not the packaging.) |

**Clarity, not cleverness (don't be a jerk to the reader).** Write at about a 6th-grade reading
level: short sentences, common words, one idea per sentence. If a newcomer would have to look a
word up, use a plainer one or say what it means. Plain words a working AV or IT person uses. No metaphor, no slogans, no
writing that reads like poetry or like AI. Headings are plain nouns a reader would search for
("Data collection", "Health, rules and alarms"), never pipeline metaphors ("Judging", "Acting",
"Around it all").

**Say what every term is for.** When you introduce a term, say when you would use it and what it
gets you, in the reader's terms, never in more internal jargon. "A secret holds a credential, such
as an SNMP community. Set it once on a location and every component below uses it."

**Systems, not rooms.** "System" is the term. An integrated system is anything built from many
devices and services working together: AV, security, fire, building systems. Never frame a system
as a room ("meeting room", "classroom", "the room works"): many systems are auditoriums, outdoor
concert venues, campus networks or a building's security. Use varied, non-room examples.

Name the whole system, never a slice of it. "An auditorium's sound system" reads as if it leaves out
the auditorium's video. A little repetition is clearer than subdividing systems. The house set of
examples, mixed so a reader sees more than AV: an auditorium's, a lecture hall's or a conference
room's AV system; a building's PA system; a hospital's nurse call system; a building's security
system. Naming a system by where it is ("a conference room's AV system") is fine; saying the room is
the system ("the room works", "the meeting room's health") is not.
Location kinds are customer data: say "the kinds of location you define" or "such as region, site
and building", never wording keyed on room or campus.

**No absolutes that are not true everywhere.** "AV has no agent" is wrong (switches speak SNMP,
some products have cloud APIs). Say "most", "usually", or name the real case.

**Introduce a concept before you use it.** Do not mention alarms in passing before saying what an
alarm is. **Parallel topics take parallel structure**: if one section is a list, its siblings are
lists too.

## 2. Who is reading

| Section | Reader | What they want |
|---|---|---|
| Getting Started | someone new, technical, deciding if Omniglass fits | what this is, why it matters, how to try it |
| Core Concepts | the same reader, going deeper | why each idea exists and how it works, in their terms |
| User Guide | an operator at the console, doing a task now | steps, with exact console labels |
| Admin Guide | an admin configuring the platform | steps, plus the one rule that bites |
| Deployment Guide | someone installing or running Omniglass | commands and settings |
| Developer Guide | an integrator or contributor | precise and denser; Architecture holds the internals |

No internal mechanics on Getting Started, Core Concepts, User Guide or Admin Guide pages unless the
reader needs them to act. Those belong in Developer Guide > Architecture.

## 3. Shape of a page

1. **Open with why**, in one to three sentences: the problem this page's idea solves for this
   reader. No preamble ("This page explains...").
2. **The body**, in the order the reader needs it. Prefer, in this order: a short list, a table, a
   code block, a numbered procedure, a paragraph.
3. **`## Limits today`** never contradicts a ruling in section 10: word a limit around it ("an
   action rule runs no multi-step flow", not "an action rule only notifies"). It appears only on Core Concepts, User, Admin, Deployment and Developer pages, only for
   a limit this reader would actually hit, one bullet each with its issue link. If a real limit has
   no issue, file one (`/file-bug`) and link it. **Never on Getting Started pages**: they introduce
   the product, they do not list its gaps.
4. **No "Next steps", "See also" or summary sections.** Link inline where the reader needs the next
   thing.
5. **Closing transition** on Getting Started pages and section or group Overview pages only: a short
   paragraph, no heading, that draws the reader to the natural next page and says what they will get
   there. Other pages end where their content ends, so a later reorder does not leave stale "next
   page" links.

## 4. Word budgets

Body words, excluding frontmatter, imports, code blocks, tables, component tags, directives and the `## Limits today` section. Numbered steps and list items count.

| Page type | Budget |
|---|---|
| Getting Started pages | up to 400; Basics, the tour of every term, up to 900 |
| Overview (a section's or group's first page) | 40 to 150 |
| Concept | 150 to 500 |
| Guide task | 100 to 450 |
| Developer and Architecture | up to 800 |

Over budget means cut the facts that matter least to this reader, not squeeze the sentences.

## 5. Sentences

- Present tense, active voice, second person for instructions ("Open the system's page").
- One idea per sentence. No hedging ("generally", "typically", "note that", "it is worth").
- No em dashes. Use commas, colons, periods or parentheses.
- Console controls in bold, exactly as the console labels them (grep `web/src`): **Acknowledge**. An
  icon-only button has no visible label: describe the icon and give its tooltip in bold, "the check
  button (**Clear this alarm**)".
- The glossary's words (`internal/vocab/terms.yaml`). Define a term once, in bold, on its home page;
  elsewhere link to that page.
- No history ("used to", "was renamed", "now"). Describe what is.
- No ADR citations in prose unless the sentence is about the decision. No issue numbers outside
  Limits today.

## 6. Truth

- **Every claim is checked in the code**: Go under `internal/` and `cmd/`, the console under
  `web/src`, seeds under `internal/seed`, config under `internal/config`, migrations under
  `db/migrations`. If you cannot confirm a claim, leave it out. When unsure what something does, the
  code is the answer, not the old page.
- **Describe only what is built** (ADR-3115). Describe a thing in full generality only as far as it
  is built: an action rule decides what happens when an alarm is raised or cleared, and the action
  built today is a notification. Do not describe unbuilt actions.
- **Commands, settings and labels are real**: a CLI command exists in the generated CLI reference, a
  make target in the Makefile, a config key in `internal/config`, a label in `web/src`.

## 7. What a page keeps, and never carries

Keeps:
- Frontmatter `title` (its sidebar label, per CLAUDE.md's docs labels) and `sidebar.order`. The
  `description` is one plain sentence of at most 25 words.
- Every `::screenshot{#id}` and `::walkthrough{#id}` directive, placed where the text discusses that
  screen. Their recipes live in the page's sidecar under `docs/src/content/shots/`.
- A guide's numbered steps each take a per-step still from one recorded walkthrough, with
  `::walkthrough-still{#id step=N}` indented under the step.
- Generated components (`<SeededSet>`, `<DriverCost>` and the rest) and their imports: they render
  facts from code, so let them carry the detail instead of restating it.
- D2 diagrams, verbatim and in order: their SVGs are pre-rendered by position. Editing one means
  re-rendering it (`/docs-diagram`).
- Links: site-absolute paths to pages that exist.

Never carries:
- `<SchemaTable>` column tables on Core Concepts pages: column detail lives on Developer Guide >
  Architecture > Data model.
- A status badge or a `:::design` fence (`TestBuiltOnly` refuses both).

## 8. Before you are done

1. Count the body words against the budget.
2. Run `go test ./internal/docslint/ -count=1`. It is light, and it refuses retired words (for
   example "place", "node"), broken label rules, unbuilt routes, permissions and commands.
3. Read the page top to bottom as its reader. Does it start with why? Would a person say each
   sentence this way? Is any system framed as a room? Does every term say what it is for?
4. Build the site (`cd docs && pnpm build`) and look at the page.

## 9. Rewriting an existing page

The old text must not shape the new page. Rewrite in three steps, each by a different hand when
agents do it:

1. **Extract facts.** Read the old page and the code. Write a short list of facts, each checked in
   code and carrying its code reference, plus what the page keeps (section 7) and its still-true
   limits. Drop opinion, history, wind-up, internals wrong for this reader, and anything the code
   does not confirm, and record why.
2. **Strip.** Reduce the page to its frontmatter, imports and D2 blocks.
3. **Write fresh** from the fact list, the code and this skill. The writer never reads the old
   prose (no `git show` or `git diff` of the page, no other branch, no built site).

## 10. Rulings log

The architect's rulings this skill encodes, newest first. Add each new one here and fold it into
the sections above.

- 2026-12-23: the console names and states, it does not explain ("Matched on", "Serial number SN4", never "Why it waits" or the same sentence on every row); teaching stays in docs, hints and learning surfaces (intro).
- 2026-12-07: plain words for everything we write, not only docs pages (comments, PRs, issues, definitions, video titles and captions); about a 6th-grade reading level; no points for clever (intro, section 1; the house style in `CLAUDE.md`, #3360).
- 2026-12-04: name what the reader gets (an application, a program), not its packaging (an archive); prerequisites name every requirement and link the official install guide; only name tools the code supports (Docker, not Podman, until it is tested) (sections 1, 6).
- 2026-12-04: Limits today is outside the word budget; icon-only buttons are named by their tooltip; a
  system may be named by where it is, never as the room itself; limits never contradict a ruling
  (sections 1, 3, 4, 5).
- 2026-12-04: action rules are described as firing notifications and/or commands, ahead of the build (#3189, High). An architect override of section 6's built-only rule for this one case; when #3189 ships it is simply true.
- 2026-12-04: name the whole system, never a subsystem ("an auditorium's AV system", not "sound system") (section 1).
- 2026-12-04: write like a teacher, start with why (section 1).
- 2026-12-04: say it the way a person would; read it aloud (section 1).
- 2026-12-04: explain from the user's experience; the professor and the projector lamp (section 1).
- 2026-12-04: closing transitions on Getting Started and Overview pages only (section 3).
- 2026-12-04: systems, not rooms; systems of any kind (section 1).
- 2026-12-04: no Limits today on Getting Started pages; a limit with no issue gets one filed (section 3).
- 2026-12-04: no `<SchemaTable>` on Core Concepts pages (section 7).
- 2026-12-04: clarity over cleverness; plain headings; say what every term is for; no absolutes (section 1).
