## wait-keyed-on-a-clear-misses-a-lost-cause (fixed; found by the #3656 review)

- **Cue:** something is held quiet while a cause explains it, and the code that lets it go waits
  for one event on that cause (its root alarm clearing, its parent closing). The same code can
  learn that the cause no longer explains it, and does nothing until the event comes. Or the link
  to the cause is a foreign key with ON DELETE SET NULL, and null also means "never had one".
- **Failure:** the cause stops applying without the event. A rule read the average of a room's
  temperature sensors, and its alarm opened quiet under sensor-1's outage. Sensor-1 was taken out
  of the slot with its own alarm still open. The room was still too warm by the other two, but the
  alarm waited for sensor-1's alarm to clear, so nobody was ever told. Deleting sensor-1 was worse:
  the link went null and no query could tell the alarm from one that was told when it opened.
- **Fix:** ask "does the cause still explain this?" each time, and keep the wait only for a cause
  that ended in the normal way. Let go at once when it stopped applying. Record a deleted cause
  where every delete path must pass (`alarm.root_gone`, set by a trigger the foreign key's own
  update fires), and have the query that finds due work read that record, so a restart loses
  nothing. Test each way a cause can go: its member leaves, it is deleted, its severity changes,
  the rule that linked them is edited (`correlateSystemAlarmsMany`, `dueSystemConsequenceSQL`,
  internal/storage/system_alarm_lost_root_test.go).
