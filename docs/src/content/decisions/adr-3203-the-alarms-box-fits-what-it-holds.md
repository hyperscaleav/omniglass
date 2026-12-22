---
title: "The Alarms box fits what it holds"
date: 2026-12-15
status: Accepted
summary: "The Overview of a system and of a component shows its active alarms in one shared box titled Alarms. It is as tall as the alarms in it, and with none it is not drawn at all. The page may move when an alarm opens or clears."
refs: [3203, 2006, 2568, 3645, 3671]
---

- **Date:** 2026-12-15 | **Status:** Accepted | **Pages:** [Explore](/user-guide/basics/fleet/), [alarms](/user-guide/daily-work/alarms/)
- **Decision:** A system's page and a component's page share one box, titled **Alarms**, that fits what it holds: no box when nothing is alarming, up to three alarms in full, and a scroll past three. The page moves when an alarm opens or clears, and that is accepted. An alarm that another one in the box caused sits under its cause, level with it, and says "caused by the alarm above".
- **Context:** This replaces the fixed height a system's page reserved so that nothing moved (#2006, #2568). On a healthy system that was a large empty box, titled "Why", at the top of the page, and it cost more on every quiet visit than the page moving does on a rare one. The alarm strip indented a caused alarm and gave no reason, so it read as a layout slip. It also made the caused alarm look minor, when it is often the system's own alarm, the one that sets its health.
- **Amended (#3671):** Each alarm is one line, with the same thing in the same place on every line, and the Alarms page uses the same lines. The box shows four lines in full, not three. An alarm that another one caused no longer sits level with it and says "caused by the alarm above": it is folded under its cause, which says "caused 3 alarms", and opens as a card with a line from the cause to each. A fold shows the worst severity inside when it is worse than the cause's, and the count in the title holds every alarm, so a fold never hides one. Everything that does not fit on a line is in a side panel, one click away. The lines had grown to hold a slot, a rule, a cause and five buttons, so they wrapped, and one failure read as many.
