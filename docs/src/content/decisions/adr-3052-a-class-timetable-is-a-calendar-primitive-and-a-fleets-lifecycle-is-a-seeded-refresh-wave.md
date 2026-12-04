---
title: "A class timetable is a calendar primitive, and a fleet's lifecycle is a seeded refresh wave"
date: 2026-12-04
status: Accepted
summary: "Accepted: the lab calendar gains a timetable a manifest declares once by name and any standard books by, periods on a class-hour grid on the days of a term, and nothing on a day out of session; and a scenario may declare a refresh wave, each room a seeded band (new, mid-life, past its refresh) and an age in it, from which the seed dates every component's install-date; warranty-end is the product's manufacturer term after that install, and end-of-support and end-of-life are fixed dates set once on the product and inherited, as the architect ruled (no room or integrator warranty). The university scenario uses both; corporate declares neither, so its plan, its calendar and its plan digest are unchanged. A scene names a building as <archetype>@<building>."
refs: [3052, 2314, 2757, 2863, 2934]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [scale labs](/developer/lab-scale/#the-university-scenario-and-the-campus-scene), [simulation](/architecture/simulation/#the-lab-calendar)
- **Decision:** (#3052, the architect's rulings of 2026-12-04: the timetable is built here, and the
  lifecycle is generated across the whole fleet.)
  1. **The timetable is a primitive, not a scenario's code.** `sim/calendar.Timetable` is blocks of
     equal periods on their weekdays (a start, a length, passing time, a count), the terms classes run
     and the breaks inside them, every date a month and day the same each year so a lab teaches whatever
     year it runs in. A manifest declares timetables under `calendar.timetables` and a standard's
     meeting knobs name one (`timetable: semester`); the knobs carry it to the simulator in the world
     file. A timetabled room books each period of a day in session at its `booking_rate` and holds
     nothing on any other day, walk-ins included. A room with no timetable generates exactly as before,
     the same random stream, so corporate's calendar does not move.
  2. **The refresh wave is generated and seeded; the warranty and the end dates are the product's.**
     A manifest's `lifecycle` block gives the wave's shares, every standard's refresh cycle in years
     (`refresh_years`), every placed product's manufacturer lifecycle (`warranty_years`, and the
     `end_of_support` and `end_of_life` its manufacturer announced) and pinned rooms. Each room takes a
     band by a hash of the scenario and its system name and an age in the band (new: under a year;
     mid-life: a year to its refresh; past: up to two years beyond it), so a room keeps its place at
     every size. The plan carries the age in days, not a date, so `--plan` is the same every run. The
     seed counts back from the day it runs and sets each component's `install-date`, and its
     `warranty-end` as its product's term after that install: a university integrates its own rooms,
     so there is no room or integrator warranty (the architect's ruling on #3052). A product's
     `end-of-support` and `end-of-life` are fixed calendar dates, set once on the product and inherited
     by every unit, never computed from a unit's age. The terms and dates live in the manifest, not the
     shipped catalog, because they are the lab world's made-up manufacturer facts and no install should
     carry them. A kept lab keeps its components' dates, so its fleet ages with the calendar, and a
     component with no install date (a seed stopped part way) is dated on the next run. A scenario
     without the block seeds no dates.
  3. **Every size holds the breadth.** The university's fewest sites are three, so the learner's 20
     systems are the main campus (most of the rooms), a satellite campus and a research station, each
     growing with the size (the architect's ruling on #3052); its standards are the catalog's
     templates as they stand, so a classroom is the template's display, wireless microphone and touch
     panel.
  4. **A building is a role.** A scene names a building as `<archetype>@<building>`, the place a grant
     scoped to one college's subtree is given on; it names a place, so nothing follows it.
  5. **A learner's lab carries its scenario's own scene**: `training` on `corporate`, `campus` on
     `university`, one map (`lab.SceneFor`), so `lab run --scenario university` needs no `--scene`.
- **Context:** The university needed teaching spaces that book by period and go quiet between terms,
  which 15, 30 and 60-minute slots every day cannot show, and refresh planning needed dates on every
  component rather than on a few showcase rooms. Corporate's plan digest (the perf baselines'
  comparability key) is unchanged: its manifest declares neither block, and `WritePlan` prints the
  refresh wave only for a plan that has one.
