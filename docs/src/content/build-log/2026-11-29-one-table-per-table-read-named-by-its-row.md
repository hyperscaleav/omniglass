---
title: "One table per table read, named by its row, and its missing rows removed (#2889)"
date: 2026-11-29
refs: [2889, 2877, 2910]
---

The architect's rulings of 2026-11-29 on the table-instances PR. A poll may declare `row`, the noun
one row of its table is (`row: outlet` on the PDU's outlets, `row: port` on the PoE switch's ports),
validated as one lowercase word of at most 20 letters on a poll that names rows. The instance read
lists each key's `polls` with their noun and orders the keys as their table reads lay them out, and
the console draws one table per table read: a row per instance, a column per key with its unit and
its own **Alarm on this**, each row of a several-column table opening in place to its keys'
sparklines (the vitals' spread pattern, kept over a hover popover so the history works by keyboard
and touch and never leaves the table). The first column, the counts (*3 outlets live, 1 missing*),
the confirm and the rule editor's field say the noun, else **Instance**. The operator action is
**Remove**: *Remove outlet 3 from the list? Its history stays, and it returns if the PDU reports it
again.* It calls `DELETE /components/{name}/instances/{instance}`, a soft delete following the
alarm clear, which replaces the unreleased `POST ...:end`; the CLI is `component instance delete`.
The lifecycle still says `ended`, with the reason `operator`.
