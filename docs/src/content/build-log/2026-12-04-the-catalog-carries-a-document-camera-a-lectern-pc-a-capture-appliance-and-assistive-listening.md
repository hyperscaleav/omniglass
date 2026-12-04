---
title: "The catalog carries a document camera, a lectern PC, a capture appliance and assistive listening (#3176)"
date: 2026-12-04
refs: [3176, 3052]
---

Four fictional products join the catalog, each simulated and read by its own driver over HTTP: the
Kestrel Folio D4 document camera (power, lamp, magnification, freeze, input and output resolution),
the Basalt Lectern L2 lectern PC through its management agent (heartbeat, signed-in session, uptime,
processor, memory and disk), the Shinra Capture C2 lecture-capture appliance (recording state, the
week's schedule of recorded classes and storage) and the Lyra Assist T1 FM assistive listening
transmitter (power, channel and the program audio's level). The university's small and medium
classrooms gain a lectern PC and a document camera; its lecture hall is now `lecture-hall`, a variant
of the auditorium with those two, the capture appliance and assistive listening, so the corporate
world is unchanged (ADR-3176). Each product carries its manufacturer lifecycle in the university
manifest. `spectest.Conform` and each family's tests pin the wire; the driver contract test reads
each over the real wire; `TestBehaveParityCaptureApplianceFollowsItsTimetable` holds the appliance's
recording and schedule to the room's recorded meetings through the engine.
