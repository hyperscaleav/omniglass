---
title: "A scene plants named faults inside a device, and a rule reads the room"
date: 2026-12-04
status: Accepted
summary: "A simulator family declares its device faults as data (a name, a summary, the state paths it holds), the stored impairment carries the faults planted by name, and the simulator holds them as arbiter pins under the operator's source, so clearing restores the device. Event rule criteria read the room their component serves, component.room_booking and component.room_occupancy, from the systems it is a slot-bound member of; shared gear is in use when any of its rooms is, and a booking change re-judges the rules that read it. Three official rules ship on it: light-source-worn (generalised from the campus scene's), filter-due and no-signal-in-use."
refs: [3175, 3052, 2528, 909, 2799, 2895]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [simulation](/concepts/collection/simulation/#faults-inside-a-component), [alarms and actions](/concepts/health-and-alarms/alarms-actions/#the-room-a-rule-reads), [rules](/admin-guide/automation/rules/#the-rules-that-ship), [scale labs](/developer/contributing/lab/scale/#the-university-scenario-and-the-campus-scene)
- **Decision:** (#3175, the architect's ruling on the issue, 2026-12-04.)
  1. **A device fault is a family's data.** A Go family declares `Faults`, each a name, a one-line
     summary and the state paths it holds at their values; a fault that takes an input names the state
     path of the selected input and the inputs it offers, and `{input}` in a held path stands for it.
     The catalog refuses a fault that holds a path its state does not hold. The Boreal Beam projector
     declares `lamp-near-end`, `filter-due` and `no-sync`; the Boreal Edge display declares `no-sync`.
  2. **The impairment carries them.** `impair.Impairment` gains `faults`, a list of `{name, input}` stored
     in a new `sim_impairment.faults` column and set through the same `PUT /components/{name}/impairment`,
     whole-replacement as before. The route checks each name and input against the component's family
     (`spec.CheckFault`, a 422 naming what the family offers) and the component's simulation read offers
     the family's faults as `fault_choices`. The network's plan reads only the link (`impair.Link`).
  3. **The simulator holds them as pins.** On each pull the simulator resolves each planted fault on the
     live component into pins (`(*sim.Component).FaultPins`), a fault with no input on the input the
     component has selected now, and registers them with the impairment arbiter (#2799) under the
     operator's source beside its link impairment. The arbiter's newest-pin-wins and restore-on-release
     rules apply unchanged, so a family behavior skips a held path and clearing puts the path back. This
     is the minimal primitive under #2528 (set any state path) and #909 (pin a value): pins by intent,
     never a free path, which stays theirs.
  4. **A rule reads the room.** The criteria's component gains `room_booking` (`booked`, `free`) and
     `room_occupancy` (`occupied`, `vacant`), read from the newest observed or calculated `booking-state`
     and `occupancy-state` of each system the component is a slot-bound member of, bound wherever
     `dependent_ports` is (the ingest judge, the reconcile pass, the preview). **Shared gear, a component
     in several systems, is in use when any of its rooms is**: booked when any reads booked, occupied when
     any reads occupied, free or vacant when its rooms report and none is, and empty when none reports.
     Any is the reading that never misses a room in use; the cost is a false alarm in a free room whose
     shared device another room is using, which the device's own reading makes true anyway.
  5. **A booking change re-judges.** A system's booking or occupancy sample sends its members' series no
     sample of their own, so the reconcile pass judges again, for every enabled rule whose criteria read
     the room (`Judge.ReadsRoom`), each series of each member of a system that took such a sample in the
     pass's window, inside its re-judge cap.
  6. **Three official rules.** `light-source-worn` reads the projector's `light-source-life` (the share of
     its rated life left, a new metric beside `light-source-rated-hours`) under a tenth, generalising the
     campus scene's operator rule on hours past a fixed 20,000; `filter-due` reads `filter-state` `due`;
     `no-signal-in-use` reads a display's or projector's `signal-state` `absent` while its room is booked
     and not read vacant, held 30 s. The official seed's rules gain a `component_types` selector, and
     seed after the component types it names.
- **Why:** The lab's faults were all reachability, and the problems an AV team chases in a room are
  inside devices that answer: a dim lamp, a clogged filter, no picture. Declaring each as a family's data
  keeps one mechanism (the arbiter's pins) and keeps a scene and an operator speaking intent, not paths.
  A no-signal alarm in an empty room is noise, so the rule needs the room, and the room is the systems
  a component staffs.
- **Divergence:** The campus scene's `light-source-worn` operator rule is gone, now official. The scene
  needed a sentinel other than its first event rule to set its faults once, so a scene with no rules of
  its own is laid down when its first subscription exists. At the learner's 20 systems the university
  plan holds one lecture hall, the unplugged one, so the lamp near its end sits in a classroom.
