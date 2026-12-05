---
title: "A lab runs on its place's time zone, not UTC (#3219)"
date: 2026-12-05
refs: [3219, 3052, 2874]
---

A scenario manifest now declares a `time_zone` (an IANA name, validated at load), and a site kind may
override it. Every calendar time the manifest holds (the meeting hours, a timetable's periods, terms and
breaks, a problem's `at` and its weekday and day cadence) is read on that zone's wall clock through
`time.LoadLocation`, daylight saving included, so an 08:00 `America/Denver` period books at 15:00 UTC in
January and 14:00 UTC in July. The zone rides the simulator's world per site, so a covered room reads the
same calendar in every world. `university` declares `America/Denver`. `corporate` declares `UTC` on
purpose: the perf gate pins its clock to 10:05 UTC (#2874), inside the 08:00 to 18:00 office hours, and
both committed baselines record that pin, so moving corporate west would put the pin before dawn and
change what the baselines measured; the plan digest itself does not move. Moving corporate is its own
step, a re-measure on a pin of that clock. A manifest with no `time_zone` reads UTC as before, and a UTC
calendar draws the same days as ever. `TestATimetablePeriodReadsInItsZoneThroughDaylightSaving`,
`TestUniversityTimetableRunsOnDenversClockThroughDaylightSaving`,
`TestAnArchetypesZoneOverridesTheScenarios` and `TestAnInvalidTimeZoneIsRefusedWithItsFieldPath` pin it.
