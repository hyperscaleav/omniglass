---
title: "A write of data or a link runs the rules that read it"
date: 2026-12-31
status: Accepted
summary: "A write that adds or takes away data or a link says what changed, and one path evaluates the rules that read it, on what is there now. A table lists the kinds of change and the rules each one runs, and a test fails when a write of a link skips the path"
refs: [4411, 4369, 2895]
---

- **Date:** 2026-12-31 | **Status:** Accepted | **Pages:** [what makes a rule run again](/concepts/rules/#what-makes-a-rule-run-again), [alarms and actions](/concepts/health-and-alarms/alarms-actions/)
- **Decision:** any time data or a relationship is added to or removed from a component, the rules that refer
  to it are evaluated again on what is there now (architect, 2026-12-31). The write names what changed and the
  components and systems it is about. One function, `rerunRules`, looks the change up in a table and runs each
  kind of rule listed, in the write's transaction. A rule that still trips keeps its alarm; one that does not
  lets it go by its own criteria, so a rule with its own clear criteria holds its alarm until that is true.
  A test reads the source and fails when a write of a link reaches no rerun and is not listed with the reason no
  rule reads it.
- **Context:** each writer had its own call to the rules, and a writer that forgot one left an alarm that no
  later value would move. A network link ran its port's rules by a separate path after the commit, which only
  looked at rules on the link state key, so a rule on any other key that read the connected ports ran on
  neither connect nor end. Rejected: evaluating every rule on a timer (a change to one component must not
  evaluate the fleet), and a database trigger per table (it cannot tell which rules read the change). The path
  reads the text of the source, so it sees a write of the link tables and not every write of a value. This is
  about data that is added or removed, not a value that could not be read, which closes nothing.
