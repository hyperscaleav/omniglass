---
title: "The UCC platform answers the real room and device shapes"
date: 2026-12-03
status: Accepted
summary: "Accepted: the simulated UCC platform answers the room list, dashboard, per-room, management-list and meeting-webhook shapes a real platform's reference documents, held to committed reference fixtures by a shape test. Cameras and microphones are a room's peripherals, not managed devices, read as an identified table: this amends ADR-2877 point 11 so one poll may carry an identity and an instance. Meeting and participant posts name no room; the driver reads the meeting's host, the room's own account, as the room. The dashboard page carries the live meeting and the peripherals as declared extensions until a driver can read one request per record. Bookings and participants are recorded and not collected."
refs: [2865, 2790, 1282, 2877, 3063]
---

- **Date:** 2026-12-03 | **Status:** Accepted | **Pages:** [simulation](/concepts/collection/simulation/), [drivers](/admin-guide/catalog/drivers/#paged-lists), [metrics and properties](/concepts/telemetry/properties/), [the driver spec](/developer/integration/driver-spec/)
- **Decision:**
  1. **The reference is committed.** The vendor reference's example bodies for each surface the
     platform mirrors sit beside the family (`sim/component/uccplatform/reference/`), translated into our
     vocabulary, with a README citing each doc page and the date read. A shape test fails when the
     simulator answers a field the reference does not document, or of another JSON kind.
  2. **Peripherals are the room's.** The reference's management list names room computers,
     controllers and scheduling displays; cameras, microphones and speakers appear only as a room's
     peripherals, and their disconnection as an issue. The simulated platform follows it, and the lab
     seed binds only the components the platform manages.
  3. **Amends ADR-2877 point 11: identity and instance on one poll.** A records poll may declare both:
     an identified table, each record fanned out to the owner its identity's binding names and landed
     there at the row its instance names, rows named within their owner. No complete read is
     accounted for it (that account, and the missing and ended states it drives, stays a table on the
     poll's own component), so its rows take no expiry: a row a read stops listing holds its last
     value, live to the owner's reads, until the poll stops emitting the key or the binding goes;
     an emit's static `name[instance]` suffix on an identified poll stays refused.
     A room's peripherals are read so: `peripheral-name`, `peripheral-kind` and
     `peripheral-connection`, one instance per camera, microphone and speaker, so a room with two
     cameras holds two instances. The fan-out now carries a sample's instance to its owner.
  4. **The dashboard page carries what the reference keeps per room.** The reference carries a room's
     live meeting on its details, and its peripherals on its own device-information read, one request
     per room each, which no driver can declare yet. The simulated dashboard page carries the same
     `live_meeting` object on each room, and the page's rooms' peripherals as a flat list (the
     reference's item, `id` and `name`, with the room, the kind and its status), both declared
     extensions the shape test names, so a poll reads every room's. A managed device's address, which
     the reference lists on one room's devices only, is answered there and read by no driver for the
     same reason.
  5. **Meeting posts name no room; the host does.** The reference's meeting and participant events
     are `{event, event_ts, payload: {account_id, object}}`, the object the meeting, and name no room.
     The simulated posts are that envelope. The room is the meeting's host, the room's own account on
     the platform, whose user id is the room's id, so `ucc-webhook` reads `payload.object.host_id` as
     the room's identity through the same binding. A meeting no room hosts lands on no system: its
     host is counted in the conduit's unbound inbox, quietly, and raises no fault. A participant post
     names the participant, not the headcount, which the dashboard carries. The reference has no
     device-status event; the platform's own `device.status.changed` and batched report stay its own.
  6. **Recorded, not collected.** The reference's booking fields (calendar resource, check-in) and its
     participant lists are committed as fixtures and read by no driver: bookings are their own design,
     and meetings and participants become first-class records in #3063.
- **Amended (#3633):** a binding is now a manages relationship, and the unbound inbox is now the
  service's unmatched records. A record lands on the owner the relationship names, and a meeting no
  room hosts is counted in the platform's unmatched records, quietly.
- **Amended (#3820):** a record linked to a component no longer lands on it. The platform keeps the
  record's values on itself, under the record, and the component reads them through the relationship;
  an identified table's rows for such a record are kept at `<record>/<row>`, not yet read on the
  component. A record linked to a system still lands on the system. A meeting no room hosts is kept on
  the platform the same way, under its record
  ([ADR-3820](/developer/architecture/decisions/adr-3820/)).
- **Context:** #2865 asked for what a real account reports (room status, health, issues, each
  peripheral's state, device model, address and app version), read against the vendor's published
  reference rather than from memory. Reading it showed the places our earlier shape (#2790) had
  invented: room-scoped meeting events, cameras as managed devices, a meeting on the room list. The
  architect ruled on the forks it raised (2026-12-03): the real envelope with the host mapping the
  room, and the engine amended so peripherals are instances. Item 4 is current-best and falls away
  when a poll may read one request per record.
