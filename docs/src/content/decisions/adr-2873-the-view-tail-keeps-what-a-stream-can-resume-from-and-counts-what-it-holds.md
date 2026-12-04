---
title: "The view tail keeps what a stream can resume from and counts what it holds"
date: 2026-12-04
status: "Folded into [Views](/developer/architecture/views/)"
summary: "The view tail's ring is bounded by age as well as bytes: a commit older than the two minute resume window is dropped when the next lands. Each published commit is copied to an exact-size slice and weighed at its capacity, so the byte bound is the memory retained. The ring still fills with no stream following, because a first stream's history-to-live seam needs the commits that landed between its read and its connect."
refs: [2873, 2056, 1830, 2731]
---

- **Date:** 2026-12-04 | **Status:** Folded into [Views](/developer/architecture/views/) | **Pages:** [views](/developer/architecture/views/)
- **Decision:** (#2873) Refines [ADR-1830](/developer/architecture/decisions/adr-1830/)
  item 2.
  1. **An age bound.** The ring drops a commit once it is older than `tailMaxAge`, two minutes, checked
     when the next commit lands (a `tail.MaxAge` option on the hub; the newest commit is held whatever its
     age). Two minutes is what a reconnecting stream needs: the console's hub backs off at most 30 s
     between attempts and reconnects at once when a watch's 15 minute lifetime ends, so a stream gone for
     a few failed attempts or a proxy restart resumes with no gap. A stream gone longer (a tab hidden past
     its grace) gets the `reset` it always got past the ring and reads history again. A commit exactly one
     window old is still held.
  2. **The byte bound counts what is retained.** A writer builds its landed rows by append, so the slice
     it hands the hub carries up to as much spare capacity as rows, all of which the ring pinned while
     counting only the row structs. The hub now copies each commit to a slice of exactly its length, and
     `CommitBytes` weighs a slice at its capacity and an attribute buffer at its capacity.
  3. **Not gated on a follower.** The sample lanes still fill with no stream following, unlike the change
     lane. A `/views:run` takes its cursor, and its watch connects some time after: the commits between the
     two exist only on the ring, so publishing only while a stream follows opens a gap for the first
     stream and for any reconnect that finds the follower count at zero. The age bound makes the
     fill cost what a window of ingest weighs, not what the byte cap allows.
  4. **No slimmer row.** A per-lane row (option c of the issue) is deferred: with the window the ring's
     steady size is one window of rows, and a slimmer struct would change every consumer of `tail.Row`.
- **Context:** At 300 systems the ring held about 74 MB of row structs of a 122 MB live heap, filled to
  its 64 MiB cap about seven minutes after ingest started, whether or not any stream followed. Bounding
  by age keeps what a stream can resume from and no more; weighing capacity makes the 64 MiB a real cap.
