---
title: "The speed check gates the time of Omniglass's polls, not the simulator's answers"
date: 2026-12-28
status: "Accepted"
summary: "Amends ADR-1640: the gated endpoint figure is the p95 of poll run times per protocol. The simulator's p95 answer time is kept beside it in a new class, reported, which never gates"
refs: [4155, 1640, 3140, 3072]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [lab](/developer/contributing/lab/measuring/#checking-against-the-baseline)
- **Decision:** (#4155; amends [ADR-1640](/developer/architecture/decisions/adr-1640/), item 2.) `poll_run_p95_ms` replaces `endpoint_latency_p95_ms`: the p95 of the outposts' poll runs per protocol. A run counts once, under its endpoint's protocol, however many requests it makes. `simulator_answer_p95_ms` keeps the old measurement in a fifth class, **reported**, which is shown against its baseline and never fails a check or refuses a baseline. A protocol's poll run figure gates only when every run held at least 400 poll runs of it, so 20 sit in the slowest 5%; with fewer it is reported and left out of a baseline. A 300-system baseline on the reference machine was refused on websocket, the protocol polled least. The outpost counts run times into a histogram beside its request tally, sent only when the outpost's observation is read.
- **Context:** The old figure timed the simulator answering. It rose many times over (#3140) when the simulated meeting platform's lists grew to cover every location (#3072), with no sign that Omniglass got slower. It could also miss a real slowdown, since time Omniglass spent after an answer was never in it.
- **Not chosen:**
  - **A wider tolerance, or a rule for websocket alone.** Either would hide the cause, which is how few polls the figure rests on.
  - **Publishing run times as a value on each endpoint.** A p95 needs a histogram, and a new built-in value on every endpoint of every site is a product choice this check does not need.
  - **Gating both figures.** A poll waits for its answer, so a real slowdown in the simulator already shows in the poll run.
