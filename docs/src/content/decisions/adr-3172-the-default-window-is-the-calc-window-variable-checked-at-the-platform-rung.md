---
title: "The default window is the calc-window variable, checked against the tier at the platform rung"
date: 2026-12-04
status: Accepted
summary: "The default window a fold input names with `window: default` is the `json` variable `calc-window`, not the design's `calc_window`: a variable's name is an entity name, which takes no underscore. Its tier is checked where the window is known for every reader: a rule naming the default, and a `calc-window` written at the platform rung, are checked against the platform's window; a lower rung's binding is checked when a computation resolves it, and recorded as the rule's error on that owner"
refs: [3172, 3103]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [calculations](/concepts/rules/calculations/#the-default-window), [variables](/concepts/values/variables/)
- **Decision:** (#3172, slice 6 of #3103.)
  1. **The name is `calc-window`.** The #3103 design named the variable `calc_window`. A variable's
     name follows the entity name rule (lowercase letters, digits and hyphens), so `calc_window` could
     never be written; changing the rule for one name would make a variable's name unlike every other.
  2. **The tier is checked at the platform rung, and at compute below it.** A rule naming the default
     is refused at write when the platform's window (or the `last_30d` fallback) reaches past its
     fold's tier, and a platform `calc-window` write (create, update or delete) is refused when a rule
     reading the default could not read the new window, naming the rule. A location, system or
     component binding is not checked at its write: which rules read it is which owners they select
     under that rung, a selector walk per rule for a refusal that a lower retention or a selector edit
     could invalidate a moment later anyway. A computation that resolves a window past its fold's tier
     records it as the rule's error on that owner, naming the rung the window came from (by kind, not
     by name, since the state's reader may not open that location or system), and writes no value.
     The write-time refusals are best effort (a rule written during a platform write does not see it;
     no lock is taken for that race); the computation's check is the guarantee.
- **Context:** Ruling 1 on #3103 made the default window a platform variable overridable through the
  variable cascade. Checking every rung at its write was the rejected alternative: it costs a selector
  walk per rule per write and still needs the compute-time check, since a rule written concurrently
  with a platform write, or a retention lowered later, reaches the same state. There is no standard
  rung in the variable cascade (the owner arc is platform, location, system, component), so a standard
  cannot set its systems' default window; that rung was not added here.
