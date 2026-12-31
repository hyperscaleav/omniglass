# Titles and user flows

The architect approves work from the top of an issue or a PR. So the top has to say which part
of the product changes, and what a person will be able to do. This page holds those rules
([ADR-3360](https://docs.omniglass.hyperscaleav.com/developer/architecture/decisions/adr-3360/));
the templates and skills point here.

## Titles

A PR title is `<type>: <title>`. An issue title follows the same rules.

- **Name the product noun:** component, system, location, outpost, event rule, alarm. Spell it
  as the [glossary](https://docs.omniglass.hyperscaleav.com/reference/glossary/) does.
- **Say what it does, then the result.**
- **Use few pronouns.** "It", "them" and "the parts" make a reader guess.
- **Leave code names out:** no table, package or protocol names, and no wordplay.

The test: a reader who has not seen the PR knows which part of the product changed.

| Vague | Clear |
| --- | --- |
| a role on a location or a system now reaches everything in it | a role on a location covers every system and component in that location |
| editing a rule no longer rewrites or refuses the parts you left alone | the event rule form keeps the fire and clear criteria you didn't edit |

### What is checked

- The `pr-body` check refuses a PR title with "thing", "things", "something" or "stuff"
  (`VAGUE_WORDS` in `web/e2e/storylib.mjs`). Only the whole word counts, so "nothing" passes. The
  list is short on purpose, so a good title is never blocked.
- Everything else is for the reviewer: a title that does not name the product noun it changes is
  an advisory finding, with a better title.
- The check reads PR titles, not issue titles. Dependabot's and release-please's PRs are skipped.

## The top of a PR

1. The first two sentences say exactly what the PR changes, and for whom.
2. Then the video or screenshots.
3. A PR that builds a feature with a user flow links to that flow in its issue.

The limits on the body are in the [PR template](../../../../.github/pull_request_template.md).

## User flows

A feature issue or an epic shows what a person will do, step by step, before anyone builds it.
The architect reads the flow and approves the design, or changes it.

- Open with two or three plain sentences. The numbered flow comes next.
- One act per line: a person does this, then this, and the result is this.
- Use product nouns.
- Use at most about eight steps.
- Write the planned behavior. It is not built yet.
- In a feature issue the flow goes inside `### Goal`, so the headings of the
  [ticket contract](labels.md#the-ticket-contract) stay the same. In an epic it goes under Outcome.
- Bugs, chores and docs tickets need no flow. An old issue gets one when it is next to be built.

An example:

> A person can use one event rule for a second product, without writing the rule again.
>
> 1. A person opens an event rule that already watches one product.
> 2. The person adds a second product to the event rule and saves.
> 3. A component of the second product reports a bad value.
> 4. The event rule raises an alarm on that component.

### When the path splits

Add a small flowchart under the list, in a code block marked `mermaid`. GitHub draws it, as it
draws this one:

```mermaid
flowchart TD
  A[A person saves the event rule] --> B{May the person edit it?}
  B -- yes --> C[The event rule is saved]
  B -- no --> D[The page says why it was not saved]
```

### A decision with no screen

For an architecture decision, follow the data or the request in place of a person:

> 1. An outpost reads a temperature from a component.
> 2. The outpost sends the reading to the server.
> 3. An event rule finds the temperature over its limit.
> 4. The event rule raises an alarm on the component.
