---
title: "A scene plants named faults inside a device, and a component alarm is one box's truth"
date: 2026-12-04
status: Accepted
summary: "A simulator family declares its device faults as data (a name, a summary, the state paths it holds), the stored impairment carries the faults planted by name, and the simulator holds them as arbiter pins under the operator's source, so clearing restores the device. Two official rules ship, light-source-worn (generalised from the campus scene's) and filter-due: a component alarm states a universal single-box truth, and a cross-component condition such as no picture on the input a room expects is a system-level standard rule's, a separate epic, so the no-sync fault lands a reading and no alarm."
refs: [3175, 3052, 2528, 909, 2799, 2895]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [simulation](/concepts/collection/simulation/#faults-inside-a-component), [rules](/admin-guide/automation/rules/#the-rules-that-ship), [scale labs](/developer/contributing/lab/scale/#the-university-scenario-and-the-campus-scene)
- **Decision:** (#3175, the architect's rulings on the issue, 2026-12-04.)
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
     **Amended (#3807):** a product's model may declare faults of its own on top of its family's (a
     switch's `cable-pulled-geN`, one per port the model has), so the check and `fault_choices` cover the
     family's faults plus the model's (`spec.FaultsOfProduct`, checked by `spec.CheckFaultIn`).
  3. **The simulator holds them as pins.** On each pull the simulator resolves each planted fault on the
     live component into pins (`(*sim.Component).FaultPins`), a fault with no input on the input the
     component has selected now, and registers them with the impairment arbiter (#2799) under the
     operator's source beside its link impairment. The arbiter's newest-pin-wins and restore-on-release
     rules apply unchanged, so a family behavior skips a held path and clearing puts the path back. This
     is the minimal primitive under #2528 (set any state path) and #909 (pin a value): pins by intent,
     never a free path, which stays theirs.
  4. **Two official rules, each one box's truth.** `light-source-worn` reads the projector's
     `light-source-life` (the share of its rated life left, a new metric beside
     `light-source-rated-hours`) under a tenth, generalising the campus scene's operator rule on hours
     past a fixed 20,000; `filter-due` reads `filter-state` `due`.
  5. **A component alarm states a universal single-box truth.** A dim lamp and a filter past its
     interval are true of the projector whatever room it is in. No picture on the input a room expects,
     or a routing mismatch between a switcher and a display, is a condition across the room's
     components, so it is a system-level rule on the standard, judging its slots together: a separate
     epic. Until then the `no-sync` fault plants, the driver lands `signal-state` `absent`, and nothing
     raises. (A first cut of this decision gave component rules the room's booking and occupancy and
     shipped `no-signal-in-use` on them; it cleared when the room emptied and so hid a pulled cable, and
     the architect withdrew it in favour of system-level rules. The fields, their re-judge pass and the
     rule were removed before merge.)
- **Why:** The lab's faults were all reachability, and the problems an AV team chases in a room are
  inside devices that answer: a dim lamp, a clogged filter, no picture. Declaring each as a family's data
  keeps one mechanism (the arbiter's pins) and keeps a scene and an operator speaking intent, not paths.
  Whether no picture is a fault depends on the room (which input its source is cabled to, what the
  switcher routes), which one box cannot know, so that judgment belongs to a rule over the standard's
  slots together.
- **Divergence:** The campus scene's `light-source-worn` operator rule is gone, now official. The scene
  needed a sentinel other than its first event rule to set its faults once, so a scene with no rules of
  its own is laid down when its first subscription exists. At the learner's 20 systems the university
  plan holds one lecture hall, the unplugged one, so the lamp near its end sits in a classroom.
