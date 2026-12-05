---
title: "The lecture hall is a variant of the auditorium, and its capture appliance stands beside the recording service"
date: 2026-12-04
status: Accepted
summary: "Accepted: the catalog gains a document camera, a lectern PC, a lecture-capture appliance and an assistive listening transmitter, each a fictional product with its component type, simulated family and driver. The university's classroom tiers gain a lectern PC and a document camera; its lecture hall becomes lecture-hall, a variant of the auditorium template with the auditorium's chain plus those two, the capture appliance and assistive listening, so the corporate auditorium keeps its slots and corporate's plan digest is unchanged. The capture appliance records in the room beside the recording service, which ingests what it records; both read the same recorded meetings off the lab calendar. The four drivers are corporate-lab method gaps, run by the university lab alone."
refs: [3176, 3052, 3165, 2836, 3191]
---

- **Date:** 2026-12-04 | **Status:** Accepted | **Pages:** [scale labs](/developer/contributing/lab/scale/#the-university-scenario-and-the-campus-scene), [simulation](/concepts/collection/simulation/)
- **Decision:** (#3176, the architect's added scope of 2026-12-04: assistive listening, and the
  placements by classroom tier.)
  1. **Four products, four families, four drivers.** `kestrel-folio-d4` (component type
     `document-camera`, under video devices, not under `camera`, so a slot that takes a room camera
     never takes one), `basalt-lectern-l2` (`computer`, under infrastructure devices, from a new
     fictional vendor, Basalt), `shinra-capture-c2` (the existing `recorder`) and `lyra-assist-t1`
     (`assistive-listening-transmitter`, under audio devices). Each serves a real-shaped HTTP JSON
     API and is read by its own driver over the real wire. Signals reuse the canon where one fits
     (`power-state`, `zoom-level`, `video-resolution`,
     `service-state`, `software-version`, `cpu-utilization`, `memory-utilization`,
     `storage-utilization`, `audio-level`) and add only what none carries: `lamp-state`,
     `camera-source` (its own lens or the HDMI it passes through; `video-input`, whose enum every
     display's and switcher's set-input command is checked against, is left as it was),
     `freeze-state`, `login-state`, `recording-state`, `transmit-channel`, `heartbeat-age` and
     `scheduled-recording-count`.
  2. **The lecture hall is a variant, not a new slot on the auditorium.** The university's lecture
     hall needed four slots the corporate auditorium does not carry; a slot on the shared
     `auditorium` template would leave every corporate auditorium incomplete until filled, and a
     choice would change the standard corporate creates. A variant template, `lecture-hall` (parent
     `auditorium`), declares the auditorium's slots unchanged plus `lectern-pc`, `document-camera`,
     `capture-appliance` and `assistive-listening`, as #3052 made the classroom tiers variants of the
     classroom. The university places it in place of `auditorium` (system type still `auditorium`),
     so its halls are named `main-lecture-hall-1` and so on, and the campus scene's role is
     `main/lecture-hall/projection`. `small-classroom` and `medium-classroom` gain the lectern PC and
     document camera; the corporate `classroom` and `auditorium` are untouched, and corporate's plan
     digest at 300 and 1000 matches its committed baselines.
  3. **The capture appliance stands beside the recording service.** The appliance is the box in the
     room: it records while a recorded meeting runs (`behave.CaptureState`), processes the recording
     for the recording tail after, and lists the room's recorded meetings in the week ahead as its
     schedule (`behave.CaptureSchedule`, over `SpansBetween`, whose spans now carry `Recorded`). The
     recording service stays the account's platform, which ingests what the appliance records and
     covers every room as before. Both read the calendar's one `Recorded` fact, so a lecture hall's
     appliance and the service's record for that room cannot disagree.
  4. **Corporate-lab method gaps.** The coverage test wants every driver healthy in the corporate lab
     at 20; corporate places none of this gear (out of #3176's scope), so the four drivers are listed
     in `devseed.MethodGaps` against #3191, which has the coverage test accept a healthy component in
     the lab that places it.
- **Context:** #3052 left the university's teaching spaces without the lectern gear and lecture
  capture a real one has, and the architect added assistive listening, which accessibility rules
  require by seat count in a large teaching space. No large lecture room tier exists yet (ADR-3052
  point 4), so the capture appliance and assistive listening sit in the lecture hall alone.
