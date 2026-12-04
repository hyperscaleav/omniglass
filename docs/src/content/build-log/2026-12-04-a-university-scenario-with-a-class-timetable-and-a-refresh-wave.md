---
title: "A university scenario, with a class timetable and a refresh wave (#3052)"
date: 2026-12-04
refs: [3052, 2314]
---

`omniglass lab run --scenario university` brings up a main campus of college buildings and shared
facilities, with satellite campuses and research stations as the size grows, teaching spaces the
majority at every size. Its teaching spaces book by a class timetable, 50-minute and 75-minute periods
on the days of a term, and every component carries its room's install date from a seeded refresh wave,
a warranty end from its product's manufacturer term, and its product's end of support and end of life
([ADR-3052](/architecture/decisions/#adr-3052-a-class-timetable-is-a-calendar-primitive-and-a-fleets-lifecycle-is-a-seeded-refresh-wave)).
The campus scene signs in a central operator, a college tech scoped to one building and a fleet viewer,
and unplugs a lecture hall's projector. `TestUniversityTeachingSpacesAreTheMajorityAtEverySize`,
`TestATimetabledRoomBooksByPeriodAndIsQuietOutOfSession`,
`TestUniversityLifecycleSpreadIsDeterministicAndShaped`,
`TestCampusCollegeTechSeesOnlyTheirCollegesBuilding` and
`TestCampusProjectorFaultRaisesItsAlarmAndDegradesItsRoom` pin it.
