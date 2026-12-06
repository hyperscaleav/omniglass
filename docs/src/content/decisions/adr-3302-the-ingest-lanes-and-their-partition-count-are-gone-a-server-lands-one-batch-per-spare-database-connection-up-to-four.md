---
title: "The ingest lanes and their partition count are gone: a server lands one batch per spare database connection, up to four"
date: 2026-12-06
status: Accepted
summary: "Telemetry lands from a core NATS request ([ADR-3300](/developer/architecture/decisions/adr-3300/)), so the JetStream stream, its partition transform, its durables and the lane count (`ingest.partitions`, `OMNIGLASS_INGEST_PARTITIONS`) go. Each server sizes its own landing pool from its database pool less one connection, at most four. JetStream stays enabled in this release for one job, the boot drain of an upgraded install's old stream, and goes in the next release (#3308). The heartbeat's bus round trip is a core NATS flush."
refs: [3302, 3267, 1896, 3300, 3308]
---

- **Date:** 2026-12-06 | **Status:** Accepted | **Pages:** [messaging](/developer/architecture/messaging/), [scaling](/developer/architecture/scaling/), [lab measuring](/developer/contributing/lab/measuring/)
- **Decision:**
  1. **The lanes go.** A batch is a request a server in the queue group lands and answers after the
     commit ([ADR-3300](/developer/architecture/decisions/adr-3300/)), so nothing consumes a stream:
     the `OG_TELEMETRY` stream's partition transform, its per-partition durables and their pull loops,
     the draining of partitions a smaller count left behind, and the lane test hooks are removed. A
     batch's order is the outpost's one-in-flight rule, not a stream's one batch in flight per
     partition.
  2. **The pool is derived, not configured.** Each server lands at most its database pool less one
     connection batches at once, at most four (the number of lanes the default ran, and the size when
     the pool's size is unknown), never fewer than one. The spare connection keeps the worklist pulls,
     sweeps and the API from starving behind a full intake, and the cap of four keeps landings from
     taking most of a larger pool from them. The
     pool is per process, so servers on one database each size their own, and the reason the count had
     become one stored value for the whole deployment (replicas disagreeing on a stream's transform) no
     longer exists. The `ingest.partitions` setting is removed from the schema, and a row an earlier
     build stored for it is left in the table and ignored: a boot over it is unchanged.
     `OMNIGLASS_INGEST_PARTITIONS` is deprecated and ignored, and logs a warning on every boot it is
     set. A smaller `pool_max_conns` in the DSN lowers the size; a larger one does not raise it past four,
     and more servers each land their own four.
  3. **JetStream stays for one job in this release.** An upgraded install still holds `OG_TELEMETRY`
     with batches in it, and left alone the stream would capture the telemetry subject. The boot
     moves it off every subject, lands what it stored through the same landing code (one durable, one
     batch in flight, the receipt holding a batch that already landed), and deletes it; this code is
     kept for that and for nothing else. Removing JetStream from the server is #3308, one release later.
  4. **The bus round trip is core NATS.** The heartbeat's liveness gate asks the bus a flush (a PING the
     member must answer) on the server's own connection, no longer a JetStream account request, so it
     does not depend on JetStream being enabled.
- **Context:** #3302, after #3300 moved ingest off the lanes and #3218 settled that the bus holds no
  durable state. The lanes' throughput was the partition count, and the count was a stored setting only
  to keep replicas from disagreeing on a stream's transform; with no stream to transform, the only
  limit left is the connections a landing holds. Not chosen: keeping `ingest.partitions` as the pool's
  size (a deployment-wide number for a per-process resource that the database pool already bounds),
  the database pool less one with no cap (a pool of 100 would hand 99 connections to landings and leave
  the worklist, sweeps and API one), and
  an `OMNIGLASS_` setting for the pool (the only variable that sized it was the lane count; the DSN's
  pool size is the one knob, and a second would let the two disagree). Supersedes in part
  [ADR-1896](/developer/architecture/decisions/adr-1896/) (the lane per partition, the configured
  count, the draining of past partitions and the lanes' busy accounting) and
  [ADR-3267](/developer/architecture/decisions/adr-3267/) point 7 (the partition count as one stored
  setting).
