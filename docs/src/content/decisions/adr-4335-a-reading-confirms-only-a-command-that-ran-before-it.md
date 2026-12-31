---
title: "A reading confirms only a command that ran before it"
date: 2026-12-30
status: Accepted
summary: "A command settles on a reading only when the outpost reported running it and the reading was taken after the run and arrived inside the settle window. The outpost shows the order by sending, with each reading, the ids of the commands it had run first. For a reading from another outpost, or a value pushed to the server, the server decides: it counts when it arrives after the report, or before it when it changed the value after the command was sent."
refs: [4335, 4348, 4249, 4253, 4475, 141, 2891]
---

- **Date:** 2026-12-30 | **Status:** Accepted | **Pages:** [commands](/concepts/telemetry/commands/)
- **Decision:** nothing reads as done until the outpost reports that it ran the command; with no report
  a matching value never settles it, and the command times out. A reading then settles it only when it was taken after the run and reaches
  the server inside the command's settle window, with the one exception in the ruling below. The outpost that ran the command shows the order: it
  sends, with each reading, the ids of the commands it had run before the reading started. An outpost
  that did not run it can also confirm it, and there the server decides: its reading counts when it
  arrives after the run report and inside the window, or before the report under the ruling below. An outpost from an older patch release sends no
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
- **Ruling (architect, 2026-12-30, "Yes, count it"):** a new value that reaches the server after the
  command was sent, but before the outpost's report, counts as proof. Sent means the server had handed
  the command to its outpost. The server keeps the change, and the report settles the command on it,
  when the server did not already hold the asked-for value, the change did not come from the outpost
  that ran the command (which would have listed it), the value still holds when the report arrives,
  and the report arrives inside the settle window. A value that already matched is no proof, however
  often it is sent. A component may send its new value only once, by a webhook or through another
  outpost, so without this a command that worked would time out.
- **Pushed values count** (this and the next three points were built as proposed and merged with
  [PR #4478](https://github.com/hyperscaleav/omniglass/pull/4478)). A value pushed to the server,
  which no outpost read, counts when it arrives after the run report, or before it under the ruling.
  A value a component pushes to its outpost carries that outpost's list of runs. For a pushed value
  the list takes in a command from the moment the outpost starts to send it, because the change can
  arrive before the component's answer does. A command with a settle delay, even of 0 s, still needs a complete
  table read, so a value pushed to the server never settles it.
- **A restarted outpost gets its open commands back.** An outpost keeps its list of runs in memory.
  Its first pull after a start asks the server for the commands it reported running whose settle
  window is still open, and it pulls before it connects to a component or polls one. When the server
  cannot read them it says so, and the outpost asks again on its next pull. A command it never
  reported can still be delivered again, as before.
- **Tests changed.** By reason:
  - A settle window of 0 leaves no time for a report, so a match now times out:
    `TestCommandStatusRecording` (a property and a metric) and `TestCommandIssueAPI`. `TestACommandOnAMissingInstanceDoesNotSettleOnItsStaleReading`
    and `TestDuplicateNamesDoNotBreakIngestPath` now use a 60 s window, a report and then a reading.
  - Nothing settles with no report: `TestCommandStatusRecording` now times out a match with no report
    when its window has passed.
  - Nothing settles before the report: `TestAQueuedCommandIsJudgedOnTheEndpointQueuedToCarryIt` now
    waits for the report while the command is queued, `TestARefusedUngatedCommand` now fails on a
    refusal that lands after a matching reading, and `TestCommandStatusReads` reports the run and
    then a reading where the command settled at issue.
  - A reading after the window no longer counts: `TestALostAnswerLeavesTheReadingToDecide` now
    reports inside the window and then reads, and
    `TestAnUnchangedTableValueWithNoSettleDelayShowsTheTimeOfTheLaterRead` settles inside its window
    on a read that lands.
  - An old value a fast outpost clock makes look new settles nothing, so with no later read
    `TestAPlainValueFromAFastOutpostClockKeepsTheOldTime` now times out.
  - A run report now comes first, and the end is the same:
    `TestAFixedValueCommandTypeIntendsItsValue`,
    `TestIssuingAValueParamCommandIntendsTheParamAndSettlesOnIt`,
    `TestAnOwnerLevelCommandSettlesWhenAnyInstanceAgrees`, `TestABoolCommandSettlesOnTheObservedBool`,
    `TestACommandTypeCreatedBetweenBatchesSettlesOnTheNext`,
    `TestInstanceResolvesTheSameWayInIngestReconciliationAndSettlement`,
    `TestCommandIssueAPINamesItsInstanceThroughItsParam`, `TestAnUnchangedValueWithNoTableKeepsItsTime`,
    `TestAnUnchangedEndpointValueKeepsItsTime` and `TestAnUnchangedManagedValueKeepsItsTime`.
  - The test's own timer started late, so a busy machine read a right settle as early:
    `TestSetOutletRebootCyclesTheOutletAndSettlesAfterOffThenOn` and
    `TestSetPortPoeCycleSettlesAfterOffThenOn` now check the 10 s delay by the server's issue and
    settle times.
- **Limits:** an outpost that did not run the command cannot say whether its reading came before the
  run, so an old reading that a second outpost held back can still settle a command: after the report,
  or before it under the ruling ([#4475](https://github.com/hyperscaleav/omniglass/issues/4475)). A
  value pushed while the command is being sent can settle it too, when the component pushes its old
  value again and that value is the one asked for.
