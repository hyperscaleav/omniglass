---
title: "A calc input reads one instance, so outlet calc rules survive the backfill (#2905)"
date: 2026-12-02
refs: [2905, 2891, 2877]
---

The #2891 backfill moved the PDU's `outlet-N-state` series onto `outlet-state` instances, but a calc
rule reading one of the old types could not follow: its input named a key and no instance, so it kept
the retired type alive and read nothing new. A calc rule input now carries an optional `instance`
(`calc_rule_input.instance`, migration `20261202200000`): the input reads that one instance of its key
on each owner, current values or a window's samples, on a component or each system member, and one rule
may read a key at several instances. An empty instance reads every instance, as before, so no stored
rule changes what it computes. A one-time backfill (`20261202200100`) then rewrites each calc input on
a shipped `outlet-N-state` to `outlet-state` at `N`, bumps and audits the rule, rebuilds its state and
marks, and deletes the old types nothing else names. The console's calc rule form gains an Instance
field per input and shows a held input as `outlet-state[3]`, and an edit of a rule's inputs now carries a
windowed input's window through rather than dropping it (the form has no window field yet). Tests: `TestOutletCalcRulesSurviveTheBackfill`
(the same values before and after both backfills, on real Postgres, and a re-run changes nothing),
`TestCalcInputReadsANamedInstance`, `TestCalcWindowedInputReadsANamedInstance`, and the draft and page
tests in `calc_rules.test.ts` and `CalcRules.test.tsx`.
