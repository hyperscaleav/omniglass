<!--
TITLE: "<type>: <what someone can now do, or what is fixed>", in plain words.
type = feat | fix | docs | ci | chore | refactor | test | perf (CI enforces it).
No code names in the title (no table, package or protocol names). Examples:
  feat: write a rule once, then turn it on for any product, device or system
  fix: a lost database no longer freezes outpost check-ins

BODY: a reviewer should get the point in under a minute. Write the top for a
newcomer at a 6th-grade reading level. The pr-body check enforces this shape
(web/e2e/storylib.mjs): 2 to 4 sentences and at most 80 words above the video,
no backticked names in them, a story or "story: none (<reason>)", a Needs you
line and a Risk line, and at most 16 lines before the fold.
-->

Say what changed, for whom, and why it matters, in two to four plain sentences.

<!-- omniglass-demo-clip -->
<!-- /omniglass-demo-clip -->

**Needs you:** nothing
**Risk:** low, reversible

Closes #

<!-- Optional: what an agent should try first when a maintainer adds
run:agent-test. One plain sentence each, naming who does it:

**Try this**
- as the operator, acknowledge an alarm, then check it stays so after a reload
-->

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
