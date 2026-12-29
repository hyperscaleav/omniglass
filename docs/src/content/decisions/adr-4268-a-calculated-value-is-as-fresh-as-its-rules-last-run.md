---
title: "A calculated value is as fresh as its rule's last run"
date: 2026-12-29
status: "Accepted"
summary: "The one hour limit on a calc rule's inputs is judged by when a value was last seen, not when it last changed. For another rule's output that is when that rule last ran. A rule that reads another rule's output runs again by the clock, since a steady output lands nothing on it. Amends ADR-0148"
refs: [4268, 1142, 3419]
---

- **Date:** 2026-12-29 | **Status:** Accepted | **Pages:** [calculations](/concepts/rules/calculations/), [fleet basics](/user-guide/basics/fleet/), [state placement](/developer/architecture/state-placement/)
- **Context:** a property is stored only when it changes, and so is a calc rule's output. The one hour limit
  read the time a row was stored. So a value that was right, and read every 30 seconds, was left out as stale
  once it had not changed for an hour. The rules that read it then gave wrong answers or none.
- **Decision:**
  1. **Last seen, not last changed.** A collected value goes by when collection last observed it. A calculated
     one goes by when its rule last worked it out, and only while that rule still runs there and still writes
     that key. A figure over a closed window, such as last month, stands until the window rolls over.
  2. **A rule over another rule's output runs by the clock.** It is due again 25 minutes after it last ran, or 5
     when it left an input out as stale. It uses the due time windowed rules already had.
  3. **A rule that takes over a key writes the value once under its own name,** though the value is the same.
     The row then says which rule stands behind it.
  4. **The server says what is wrong with a calculated value,** and the console only shows it. The console does
     not judge by age, since it cannot tell a closed window from a rule that stopped.
- **Rejected:** storing a row each time a rule runs: a steady value would fill the history with copies. Marking
  each reader when a steady rule runs: a statement for each owner on every run, and a rule over a closed window
  runs once a month, so its readers would still go quiet. A longer limit: it hides the fault for longer.
- **Cost:** a steady rule stores its state about every 25 minutes for each owner, where it was about every two hours.
