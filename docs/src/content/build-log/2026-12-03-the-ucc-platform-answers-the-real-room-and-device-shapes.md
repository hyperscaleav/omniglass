---
title: "The UCC platform answers the real room, device and meeting shapes, and the drivers read health, issues and each peripheral (#2865)"
date: 2026-12-03
refs: [2865, 2790, 2877, 3063]
---

The simulated UCC platform now answers the shapes a real cloud platform's API reference documents, not
the sliver we had designed from memory. The reference's example bodies are committed beside the family
(`sim/component/uccplatform/reference/`, a README citing each doc page and the date read), and a shape
test fails the moment the simulator answers a field the reference does not document.

The room list carries the reference's fields and statuses (`Available`, `InMeeting`, `Offline`). A new
dashboard list rates every room (`healthy`, `warning`, `critical`), names its issues in the reference's
words when the arbiter unplugs a controller, a scheduling panel, a camera or a microphone, names the
room's selected camera, microphone and speaker, and carries the meeting it holds. The management list
answers the reference's device shape (model, vendor, app version, type and status numbers) and lists only
the components the platform manages: a camera or a microphone is a room's peripheral, so the lab seed no
longer binds them as devices. One room's details and one room's devices answer too, through a new
simulator primitive: a route may name a path segment (`/api/rooms/{id}/devices`). Each issue that appears
or clears posts a `room.issue` post in the reference's shape.

`ucc-rooms` gains a dashboard poll and a peripherals poll, and fans out `room-status`, `platform-health`,
`platform-issue`, `meeting-topic` and `meeting-host` beside `participant-count`, and each room's
peripherals as instances (`peripheral-name`, `peripheral-kind`, `peripheral-connection`): a room with two
cameras holds two. That needed the engine to read an identified table, one poll carrying an identity and
an instance, which amends ADR-2877 point 11; the fan-out now carries a sample's instance to its owner.
The devices poll reads `model-number`, `manufacturer` and `software-version` with the platform status. `ucc-webhook`
reads the room issue post as a `room-issue` event on the room's system. The driver contract test covers every
one. Bookings left the platform's room list (they are the scheduling platform's, being redesigned), and
the reference's participant lists are recorded for #3063. Why the peripherals are instances and the
live meeting rides the list is
[ADR-2865](/architecture/decisions/#adr-2865-the-ucc-platform-answers-the-real-room-and-device-shapes).
