---
title: "The driver spec menu reads every emit and listener (#2904)"
date: 2026-12-02
refs: [2904, 2877]
---

The driver blade's spec menu drew a nameless log emit (no name since
[ADR-2877](/architecture/decisions/#adr-2877-an-instance-names-the-row-its-observer-is-its-source-and-a-missing-row-ends-after-its-tables-expiry))
as an empty chip, and worded every listener as "claims lines matching" a regex it might not have, so a
websocket listener read "claims lines matching undefined". A log emit now reads as a log line, and a
listener's line says what it claims on the transport it rides: lines, frames or messages, by prefix,
regex, event, field or header, printing only the rules it carries.
