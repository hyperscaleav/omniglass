---
title: "A reading confirms only a command that ran before it"
date: 2026-12-30
status: Accepted
summary: "A command settles on a reading only when the outpost reported running it and the reading was taken after the run and arrived inside the settle window. The outpost shows the order by sending, with each reading, the ids of the commands it had run first. For a reading from another outpost the server decides, by its arrival after the report."
refs: [4335, 4348, 4249, 4253, 141, 2891]
---

- **Date:** 2026-12-30 | **Status:** Accepted | **Pages:** [commands](/concepts/telemetry/commands/)
- **Decision:** nothing reads as done until the outpost reports that it ran the command; with no report
  a matching value never settles it, and the command times out. A reading then settles it only when it was taken after the run and reaches
  the server inside the command's settle window. The outpost that ran the command shows the order: it
  sends, with each reading, the ids of the commands it had run before the reading started. An outpost
  that did not run it can also confirm it, and there the server decides: its reading counts when it
  arrives after the run report and inside the window. An outpost from an older patch release sends no
  ids. A command it ran settles by the server's order alone: on a matching reading that arrives after
  the report, or on a value that changed to match after the command was issued (for a metric, a
  matching sample dated after it), once the report is in.
- **Context:** a component often shows the asked-for value already, so a match proves nothing by
  itself. A reading taken before a command and held back by a lost link settled it, and a command
  nobody ran settled on the old value when its window closed. Having the outpost send the time of its
  run, for the server to compare with the reading's time, was rejected: it breaks when that clock
  jumps. Leaving it as a named limit was rejected too.
- **Changes:** an early match no longer settles a command before its report, as
  [ADR-0141](/developer/architecture/decisions/adr-0141/) allowed, so a refusal that arrives after a
  matching reading now fails the command.
