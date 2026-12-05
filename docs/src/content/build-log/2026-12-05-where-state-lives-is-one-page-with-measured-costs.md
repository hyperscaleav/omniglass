---
title: "Where state lives is one page, with each home's cost measured (#3216)"
date: 2026-12-05
refs: [3216, 2617, 3218]
---

The developer guide gains [Where state lives](/developer/architecture/state-placement/): the three
homes for server state (Postgres through the Storage Gateway, NATS JetStream buckets and streams,
process memory), a decision flow for placing a new piece of state, the rule that every component is
designed for several replicas against one database and one bus, and worked examples from the code.
Its cost table is rendered from a committed run of the new `make state-bench` (`internal/statebench`),
which measures a Postgres upsert, batched upsert and point read beside JetStream KV put, get and
compare-and-swap, a coalescing stream's publish and fetch (file and memory storage, R1 and a three-server
R3), and a mutex-guarded map, at 64 B and 1 KiB, on an 8-core, 16 GiB test host.
`TestRunWritesAReport` runs the whole bench at a tiny count and reads its JSON back.
