<!--
TITLE: "<type>: <what someone can now do, or what is fixed>", in plain words.
type = feat | fix | docs | ci | chore | refactor | test | perf (CI enforces it).
Name the part of the product (component, system, outpost, event rule, alarm),
say what it does, and say the result. Few pronouns, no code names. The check
refuses "thing", "things", "something" and "stuff".

| Vague | Clear |
| --- | --- |
| a role on a location or a system now reaches everything in it | a role on a location covers every system and component in that location |
| editing a rule no longer rewrites or refuses the parts you left alone | the event rule form keeps the fire and clear criteria you didn't edit |

The rules are in .claude/skills/contribute/references/titles-and-flows.md.

BODY: a reviewer should get the point in under a minute. Write the top for a
newcomer at a 6th-grade reading level. The pr-body check enforces this shape
(web/e2e/storylib.mjs): 2 to 4 sentences and at most 80 words above the video,
no backticked names in them, a story or "story: none (<reason>)", a Needs you
line and a Risk line, and at most 16 lines before the fold. The first two
sentences say exactly what the PR changes and for whom. A PR that builds a
feature with a user flow links it under Closes: **User flow:** in #123
-->

Say what changed and for whom in the first two sentences, then why it matters. Two to four plain sentences in all.

<!-- omniglass-demo-clip -->
<!-- /omniglass-demo-clip -->

**Needs you:** nothing
**Risk:** low, reversible

Closes #

<details><summary>Details for reviewers</summary>

<!-- Everything a reviewer may want to check, kept out of the way. Short bullets. -->

- **Scope:** what is in; what was cut on purpose; deferred work as #issue links
- **Proof:** the behaviors the tests prove, each failing before and passing after;
  `make test` run fresh (paste the tail below)
- **Docs:** pages changed; any ADR
- **Review:** what the reviewer found and how it was fixed
- **Screenshots:** any changed console screen, captured live

```
$ make test
... (paste the tail) ...
```

<!-- A PR that closes a bug or flaky-test issue changes a test, or says why not
     on a line of its own: regression-test: none (reason)
     A PR that changes a query, an index or a migration pastes the table from
     make query-cost here, outside a code fence, or says why not on a line of
     its own: query-cost: none (reason) -->

</details>
