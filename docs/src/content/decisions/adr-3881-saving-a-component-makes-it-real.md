---
title: "Saving a component makes it real, with no hidden adding state"
date: 2026-12-22
status: Accepted
summary: "Add a component saves a normal component at **Create and test**, the same as every other create: it shows in lists at once and is kept whether or not its test passes. Nothing deletes it but a Delete the person presses ([ADR-3881.2](/developer/architecture/decisions/adr-3881-2/)): Back saves on top of it, a refused save keeps it, Cancel asks Delete or Keep it, and leaving keeps it. The being-added mark (`component.adding_since`), `POST /components/{name}:finishAdding` and the `abandoned-add-sweep` clock job are gone. Supersedes [ADR-3546](/developer/architecture/decisions/adr-3546/)."
refs: [3881, 3546, 3870]
---

- **Date:** 2026-12-22 | **Status:** Accepted | **Pages:** [add a component](/user-guide/fleet-setup/add-a-component/), [time](/developer/architecture/time/), [workers](/developer/architecture/workers/)
- **Decision:**
  1. **Save is save.** **Create and test** creates the component and its endpoint with no mark. The component is listed, counted and on the Explore canvas at once, before its test runs.
  2. **Only a pressed Delete deletes.** The design standard of [ADR-3881.2](/developer/architecture/decisions/adr-3881-2/): the console never deletes what was saved unless the person presses a Delete button and confirms it. **Back** from the test, and the test's **Fix the credentials** or **Fix the endpoint**, go to an earlier step and keep the component; **Save and test** updates the endpoint in place (its inputs and collector) and tests again. Back stops at the Endpoint step, and the driver is fixed once saved: the product, the system and the location are changed on the component's own page.
  3. **Cancel asks, leaving does not.** **Cancel** after the save opens a confirm: **Delete** removes the endpoint, then the component; **Keep it** keeps both and goes to Explore. The Explore link, closing the tab, a reload or another page keeps it, with no prompt, now or later.
  4. **A refused save keeps what it made.** When the first save makes the component but the server refuses its endpoint (or its slot), the component is kept, the Endpoint step shows the refusal, and the next **Save and test** creates the endpoint.
  5. **Forward only.** A new migration drops `component.adding_since` and its index. The migration that added them stays as applied. A row still marked when the drop runs becomes a normal component.
- **Context:** ADR-3546 (#3870) hid a component until the page's last step and swept it after 30 minutes, so a closed tab left nothing behind. That hidden state held the component's name, still counted in totals, and could delete a device a slow tester meant to keep. One plain rule is easier to predict: save makes it, and the test checks it. Rejected: Back deleting the saved component so a retry starts clean (a delete nobody pressed); a dry run that tests the device before anything is saved (#3878, closed: a large build through the outpost path and secrets, and still a second path); keeping the sweep beside a plain save (with no hidden state there is nothing for it to sweep).
