---
title: "The view tail keeps only what a stream can resume from (#2873)"
date: 2026-12-04
refs: [2873, 2056]
---

The view tail's ring was bounded by commits and bytes alone, so at 300 systems it filled to its 64 MiB
cap and sat there, and its byte count missed the spare capacity of the slices it held. It now drops a
commit older than a two minute resume window and holds each commit in an exact-size slice weighed at its
capacity ([ADR-2873](/architecture/decisions/#adr-2873-the-view-tail-keeps-what-a-stream-can-resume-from-and-counts-what-it-holds)).
`TestRingDropsCommitsOlderThanItsAgeBound`, `TestResumeAtTheEdgeOfTheAgeWindow` and
`TestRingRetainedHeapStaysUnderItsByteBound` pin it.
