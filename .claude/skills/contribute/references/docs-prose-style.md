# Docs prose style

The house style for every hand-written docs page (epic #3177). Every writer, person or agent, works from this guide.

Goal: the least text that lets a reader understand and act. Every sentence earns its place or goes.

## Clarity first (architect's rules, 2026-12-04)
- Concise means the fewest words that are still clear. It never means vague, clever or abstract. We get points for clarity, not cleverness. Docs must not read like poetry or like AI.
- Use plain human terms a working AV or IT person uses. Explain an idea in the reader's world before naming the Omniglass term for it.
- For every term you introduce, say what it is FOR: when you would use it and what it gets you. ("When a value is shared by many components, such as a site's NTP server, store it once as a variable at the location; everything below inherits it. When it is sensitive, use a secret.") Never introduce a term and then explain it with more internal jargon.
- No absolutes that are not true everywhere ("AV has no agent" is wrong: switches speak SNMP, some products have cloud APIs). Say "most", "usually", or name the real case.
- Headings are plain nouns a reader would search for: "Data collection", "Rules and alarms", "Actions and notifications". No metaphor or gerund-of-the-pipeline headings ("Judging", "Acting", "Around it all").
- Parallel topics take parallel structure: if one section is a list of terms, its sibling sections are lists too.
- Introduce a concept before you use it (do not mention alarms in passing before saying what an alarm is).
- Describe what a thing does in full generality only if built: e.g. an action rule decides what happens when an alarm is raised or cleared; the action built today is a notification. Do not describe unbuilt actions.

## The reader
- Getting Started / Core Concepts: someone new to Omniglass, technical, not yet a user. They want "what is this and why does it matter".
- User Guide: an operator at the console, doing a task now. They want steps.
- Admin Guide: an admin configuring the platform. Steps plus the one rule that bites.
- Deployment Guide: someone installing or running it. Commands and settings.
- Developer Guide: an integrator or contributor. Precise, can be denser.

## Shape of a page
1. One or two sentences: what this is and why the reader cares. No preamble, no "This page explains".
2. The body, in the order the reader needs it. Prefer, in this order: a short list, a table, a code block, a numbered procedure, a paragraph.
3. `## Limits today` only on Core Concepts, User Guide, Admin Guide, Deployment and Developer pages, and only for a limit this page's reader would actually hit (one bullet each, issue link). Never on Getting Started pages: they introduce the product, they do not list its gaps.
4. No "Next steps", "See also" or summary sections. Link inline where the reader needs the next thing.
5. Closing transition (architect, 2026-12-04): Getting Started pages and section or group Overview pages end with a short paragraph (no heading) that draws the reader to the natural next page and says what they will get there. Other pages do not, so a later reorder does not leave stale "next page" links.

## Length budgets (body, excluding frontmatter, imports, code blocks and tables)
- Overview pages: 40 to 150 words.
- Concept pages: 150 to 500 words.
- Guide task pages: 100 to 450 words.
- Architecture / reference-like Developer pages: up to 800 words.
If the facts need more, cut the facts that matter least to this reader; say in your report what you cut.

## Sentences
- Present tense, active voice, second person for instructions ("Open the system's page").
- One idea per sentence. Short words. No hedging ("generally", "typically", "note that", "it is worth").
- No em dashes. Use commas, colons, periods, parentheses.
- Name console controls exactly as the console labels them, in bold: **Acknowledge**.
- Use the glossary's words (internal/vocab/terms.yaml). Define a term once, in bold, where it first appears on its home page; elsewhere link to that page.
- No ADR citations in prose unless the sentence is about the decision. No issue numbers except in Limits today.
- No history ("used to", "was renamed", "now"). Describe what is.
- No internal mechanics on Getting Started, Concepts, User or Admin pages unless the reader needs them to act; those belong in Developer Guide > Architecture.

## Write like a teacher (architect, 2026-12-04)
- Approach every page the way a good teacher approaches a lesson. Start with why: why does this concept exist, what problem does it solve, and why should the reader care before you say what it is or how to use it.
- Then explain the concept the way you would to a student: build from what they already know, one idea at a time, with a concrete example, so they come away understanding the point rather than a list of terms.
- If a section does not help the reader understand why or how, it does not belong on the page.

## Explain from the user's experience (architect, 2026-12-04)
- Lead with what the person using or running the system experiences, in a concrete everyday example, then the mechanism. Example: "A professor does not care that the switcher, the DSP and the control system are fine if the projector lamp is out: for them the system is broken. And a backup device can fail without anyone noticing." Not: "Health is reported for the whole system."
- Plain, warm, direct sentences, like a colleague explaining it. No slogans.
- Read every sentence aloud in your head: if a person would not say it that way, rewrite it. Clipped, telegraphic phrasing ("defines each one in a line", "in the order data travels") is out; say it the way you would to a colleague.

## Systems, not rooms (architect, 2026-12-04)
- "System" is the term. An integrated system is anything built from many devices and services working together: AV, security, fire, building systems, and more. Omniglass monitors each device but reports whether each system works, because that is what users and operators experience.
- Never frame a system as a room ("meeting room", "classroom", "conference room", "the room works"). Many systems are not rooms: an auditorium's sound system, an outdoor concert venue, a campus video network, a building's access control. Use varied, non-room examples.
- Location examples: do not key wording on room or campus; location kinds are customer data ("such as region, site and building", or "the kinds of location you define").

## Never on Core Concepts pages
- `<SchemaTable>` column tables: column detail belongs to Developer Guide > Architecture > Data model. Drop the tag (and its import if unused).

## Keep exactly
- Frontmatter (title, description, sidebar.order). Rewrite `description` to one plain sentence of at most 25 words.
- Every `::screenshot{#id}` and `::walkthrough{#id}` directive (place each where the text discusses that screen).
- Every import and generated component (`<SchemaTable .../>`, `<SeededSet .../>`, etc.): they render facts from code; keep them and let them carry the detail instead of restating it.
- Links: site-absolute paths to existing pages only (the page list is given to you).

## Truth
- Every claim must be supported by the facts list or by code you read yourself. If you cannot confirm a claim in code, leave it out.
- Describe only what is built.

## Retired words
The docs lint refuses retired vocabulary (internal/docslint/docslint.go, the vocabulary denylist). Before reporting, grep your pages for the denylist's patterns, e.g. `go test ./internal/docslint/ -run TestVocabulary -count=1` (it is light; run it). "place" and "places" are retired: write location, site, room, or rephrase.
