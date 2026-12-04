---
title: "A class timetable is a calendar primitive, and a fleet's lifecycle is a seeded refresh wave"
date: 2026-12-04
status: Accepted
summary: "Accepted: the lab calendar gains a timetable a manifest declares once by name and any standard books by, periods on a class-hour grid on the days of a term, and nothing on a day out of session; and a scenario may declare a refresh wave, each room a seeded band (new, mid-life, past its refresh) and an age in it, from which the seed dates every component's install-date; warranty-end is the product's manufacturer term after that install, and end-of-support and end-of-life are fixed dates set once on the product and inherited, as the architect ruled (no room or integrator warranty). The university scenario uses both; corporate declares neither, so its plan, its calendar and its plan digest are unchanged. A scene names a building as <archetype>@<building>."
refs: [3052, 2314, 2757, 2863, 2934, 3165]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [scale labs](/developer/contributing/lab/scale/#the-university-scenario-and-the-campus-scene), [simulation](/concepts/collection/simulation/#the-lab-calendar)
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
     growing with the size (the architect's ruling on #3052); every standard is a catalog template.
  4. **Classrooms come in tiers by seats.** Common published university AV standards band teaching
     rooms by seats, each tier adding to the one below: a seminar (under about twenty), a small
     classroom (up to about thirty: a large flat panel, the panel's own audio, no voice lift), a medium
     classroom (about thirty to a hundred: a projector and screen, ceiling speakers on an amplifier or
     DSP, a lectern gooseneck and a wireless lav for voice lift, a presentation switcher, a control
     processor and touch control), a large lecture room and a lecture hall. The `classroom` standard
     template gains a choice, `presentation`, as the huddle room's `conferencing` is one: `flat-panel`
     (its main display, the default, the three slots it always had) or `projection` (a projector, a
     lectern gooseneck, two ceiling speakers on an amplifier, a presentation switcher and a control
     processor). The template had no optional slot, and a slot no component need fill is not a slot
     (`Slot.Quorate`), so an alternate is the one way a standard leaves slots empty; corporate's
     classrooms answer `flat-panel` and place exactly what they did, so its plan digest is unchanged.
     Two variant templates of the classroom carry the tiers, `small-classroom` (the flat panel and
     touch control) and `medium-classroom` (the projection room, with the instructor's lav), and the
     university places both on the `class` system type, the medium the most common; the hybrid
     seminar room (`mr75`) is its under-twenty tier and the lecture hall (`auditorium`) its largest. A
     large lecture room tier is left out: the auditorium template it would narrow is the lecture
     hall's, and a manifest places a template once, so it needs a template of its own. A lectern PC, a
     document camera, wireless presentation, a capture appliance and assistive listening are no
     catalog product yet (#3176), so no tier places one.
  5. **A building is a role.** A scene names a building as `<archetype>@<building>`, the place a grant
     scoped to one college's subtree is given on; it names a place, so nothing follows it.
  6. **A learner's lab carries its scenario's own scene**: `training` on `corporate`, `campus` on
     `university`, one map (`lab.SceneFor`), so `lab run --scenario university` needs no `--scene`.
- **Context:** The university needed teaching spaces that book by period and go quiet between terms,
  which 15, 30 and 60-minute slots every day cannot show, and refresh planning needed dates on every
  component rather than on a few showcase rooms. Corporate's plan digest (the perf baselines'
  comparability key) is unchanged: its manifest declares neither block, and `WritePlan` prints the
  refresh wave only for a plan that has one.
