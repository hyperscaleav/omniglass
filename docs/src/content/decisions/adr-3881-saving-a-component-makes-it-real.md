---
title: "Saving a component makes it real, with no hidden adding state"
date: 2026-12-22
status: Accepted
summary: "Add a component saves a normal component at **Create and test**, the same as every other create: it shows in lists at once and is kept whether or not its test passes. Leaving the page keeps it, and nothing removes it later. The being-added mark (`component.adding_since`), `POST /components/{name}:finishAdding` and the `abandoned-add-sweep` clock job are gone. Supersedes [ADR-3546](/developer/architecture/decisions/adr-3546/)."
refs: [3881, 3546, 3870]
---

- **Date:** 2026-12-22 | **Status:** Accepted | **Pages:** [add a component](/user-guide/fleet-setup/add-a-component/), [time](/developer/architecture/time/), [workers](/developer/architecture/workers/)
- **Decision:**
  1. **Save is save.** **Create and test** creates the component and its endpoint with no mark. The component is listed, counted and on the Explore canvas at once, before its test runs.
  2. **Leaving keeps it.** **Cancel**, closing the tab, a reload or moving to another page deletes nothing, now or later. A saved component that fails its test is still kept; its own page deletes it like any other.
  3. **Going back is the one way out.** **Back** from the test, and the test's **Fix the credentials** or **Fix the endpoint**, still take the component and its endpoint out, because the operator chose to change what was saved and the next try starts clean. The test step says so.
  4. **Forward only.** A new migration drops `component.adding_since` and its index. The migration that added them stays as applied. A row still marked when the drop runs becomes a normal component.
- **Context:** ADR-3546 (#3870) hid a component until the page's last step and swept it after 30 minutes, so a closed tab left nothing behind. That hidden state held the component's name, still counted in totals, and could delete a device a slow tester meant to keep. One plain rule is easier to predict: save makes it, and the test checks it. Rejected: a dry run that tests the device before anything is saved (#3878, closed: a large build through the outpost path and secrets, and still a second path); keeping the sweep beside a plain save (with no hidden state there is nothing for it to sweep).
