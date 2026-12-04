---
title: "A task group over the batch budget ships in parts (#3129)"
date: 2026-12-04
refs: [3129, 1692, 1582]
---

At corporate 3,000 on the default cadence about 5.6% of the property samples the outposts collected
read `bus-refused` at the outpost hop: one poll's group rode alone in a batch over the bus's 1 MiB
`max_payload`, and the bus refused the batch whole. The spool now cuts a group over its 512 KiB budget
into parts within it, each the same task and time with a run of the samples in order and the poll's
whole table read, and sizes the budget under the bus's own `max_payload`
([outposts](/architecture/outposts/#delivery-a-batch-lands-once)).
`TestAGroupOverTheBusMaxPayloadShipsSplit` drives a group past the payload over the real bus and
Postgres: on the old spool nothing landed, now every line lands and the hop reads none refused.
