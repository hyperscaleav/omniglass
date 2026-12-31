---
title: "A caused alarm is held back only from those who can open its cause"
date: 2026-12-31
status: Accepted
summary: "A person who cannot open the alarm that caused theirs is told about their own component or system, with the cause's name as plain text. Someone who can open it hears about the cause alone. Webhooks and mailboxes are unchanged"
refs: [4510, 2895, 3633, 4174, 4464]
---

- **Date:** 2026-12-31 | **Status:** Accepted | **Pages:** [alarms and actions](/concepts/health-and-alarms/alarms-actions/#who-is-told-about-a-caused-alarm), [alarms](/user-guide/daily-work/alarms/#one-outage-not-a-storm)
- **Context:** a caused alarm was held back from everyone, so the root could notify for it. But a person may
  read their own room and not the device elsewhere that took it down. They were told nothing at all.
- **Decision:** hold a caused alarm back from a person only when they can open the root, by the same rule
  as reading it. Anyone else gets the message about their own component or system, ending with the root's name
  and nothing else of it, as [ADR-3633](/developer/architecture/decisions/adr-3633/) allows. The all-clear goes
  to those who got the first message, and a promotion tells nobody a second time. This narrows
  [ADR-2895](/developer/architecture/decisions/adr-2895/)'s "people are told about the root alone".
- **Rejected:** telling everyone, which brings back the storm one root is meant to stop. A new fact in the
  message templates for the cause: an operator's own template would leave it out, and that person would not
  learn why.
