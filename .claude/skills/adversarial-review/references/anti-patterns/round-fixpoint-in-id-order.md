## round-fixpoint-in-id-order (fixed; found by the #3632 review)

- **Cue:** a set-based replacement for a judgement that used to run one item at a time. It judges
  every member of the set in one pass sorted by id (or repeats that pass until nothing changes),
  and it checks an exclusion only one level deep ("not its own root", "not the alarm that roots
  it") over a graph that can hold cycles.
- **Failure:** the serial path's order carried meaning that the id order drops. Dependencies
  loop across kinds: a switch is powered by a PDU whose management port is on that switch. The
  PDU's outage opened first, then the switch's. One at a time, the switch's alarm went under the
  PDU's. In one pass by id, the switch's outage took in the PDU's alarm, so a newer alarm was
  named the root of an older one. On a ring of four, two alarms were left naming each other.
- **Fix:** keep the serial precedence inside the set: the round's raised alarms in the order they
  were raised, each one judging what it takes in nearest first. Follow a root chain to its end
  when checking that an alarm would not come back to itself, not one level. Pin it with the loop
  cases as unit tests and a property test over random graphs: no root chain loops, and every
  chain ends at an alarm with no root (`correlate.Decide`,
  `TestDecideKeepsTheOlderOutageTheRootAcrossAKindCycle`, `TestDecideLeavesNoRootLoopInARing`,
  `TestDecideNeverLoopsOverRandomGraphs`, and in storage
  `TestACycleAcrossKindsKeepsTheOlderOutageTheRoot`).
