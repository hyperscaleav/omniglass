## satellite-outlives-the-clear-it-shadows (fixed; found by the #3253 review)

- **Cue:** a side path (a member replaced, an owner reassigned, a hand clear) closes an alarm while a
  satellite row that records the condition (a firing, a streak) is written and deleted elsewhere.
- **Failure:** the satellite outlives the clear and is read later as the condition still in force:
  a member unassigned and reassigned before the next sweep kept its firing row, the evaluator read
  the rule as firing, held instead of raising, and no alarm opened while the fault persisted (#3253).
- **Fix:** every path that ends an alarm ends the satellite with it, through the one function that
  ends a firing; and a reader treats a satellite whose alarm is gone as not in force.
