---
title: "The UCC platform answers the real room and device shapes"
date: 2026-12-03
status: Accepted
summary: "Accepted: the simulated UCC platform answers the room list, dashboard, per-room and management-list shapes a real platform's reference documents, held to committed reference fixtures by a shape test. Cameras and microphones are a room's peripherals, not managed devices. Each selected peripheral is a property type of its own because an identified record names no instance. The dashboard list carries the live meeting as a declared extension until a driver can read one request per record, and the room's own meeting, participant and device posts keep naming the room. Bookings and participants are recorded and not collected."
refs: [2865, 2790, 1282, 2877, 3063]
---

- **Date:** 2026-12-03 | **Status:** Accepted | **Pages:** [simulation](/architecture/simulation/), [drivers](/admin/drivers/#paged-lists)
- **Decision:**
  1. **The reference is committed.** The vendor reference's example bodies for each surface the
     platform mirrors sit beside the family (`sim/component/uccplatform/reference/`), translated into our
     vocabulary, with a README citing each doc page and the date read. A shape test fails when the
     simulator answers a field the reference does not document, or of another JSON kind.
  2. **Peripherals are the room's.** The reference's management list names room computers,
     controllers and scheduling displays; cameras, microphones and speakers appear only as the room's
     selected peripherals on the dashboard, and their disconnection as an issue. The simulated platform
     follows it, and the lab seed binds only the components the platform manages.
  3. **One type per peripheral.** A room's camera, microphone and speaker would be three instances of
     one type, but ADR-2877 point 11 refuses an instance on an identified record (it fans out to its
     owner's own value), so each is a type of its own: `camera-name`, `microphone-name`,
     `speaker-name` and their `-connection` states.
  4. **The live meeting rides the list.** The reference carries a room's live meeting on its details
     only, one request per room, which no driver can declare yet. The simulated dashboard list carries
     the same `live_meeting` object, a declared extension the shape test names, so one poll reads every
     room's meeting. A managed component's address, which the reference lists on one room's devices
     only, is answered there and read by no driver for the same reason.
  5. **The room's own posts keep naming the room.** The reference's meeting and participant events
     describe a meeting and name no room, and it has no device-status event. The platform's
     `room.meeting.*`, `room.participant.*` and `device.status.changed` posts keep their room and device
     ids, which is how they fan out; the room issue post is the one post in the reference's shape.
  6. **Recorded, not collected.** The reference's booking fields (calendar resource, check-in) and its
     participant lists are committed as fixtures and read by no driver: bookings are their own design,
     and meetings and participants become first-class records in #3063.
- **Context:** #2865 asked for what a real account reports (room status, health, issues, each
  peripheral's state, device model, address and app version), read against the vendor's published
  reference rather than from memory. Reading it showed the places our earlier shape (#2790) had
  invented: room-scoped meeting events, cameras as managed devices, a meeting on the room list.
  Items 3 and 4 are current-best and fall away when an identified record may name an instance and a
  poll may read one request per record.
