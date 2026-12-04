---
title: "A standard window resolves to its exact span in a zone (#3167)"
date: 2026-12-04
refs: [3167, 3103]
---

The first slice of named windows (#3103) is the primitive every later slice reads time through. A new
pure package, `internal/window`, holds the built-in standard windows the architect ruled on:
`last_<N><unit>` for a rolling span, `day`, `week` (with a start day), `month`, `quarter` and `year` in
an IANA zone, with `over(...)` for the current period and `previous(...)` for the one before. Each
resolves to an exact half-open span, gives the span before it, says when it next rolls over, and says
how far back it can reach, which the tier-aware refusal in the next slices compares against retention.
Tests pin the spans across the spring and fall daylight-saving changes, month ends, a leap day and a
year end, and walk consecutive spans in zones whose change skips midnight to show each span's end is
the next one's start. Zones come from the binary's embedded tzdata, so the host's zone database never
changes a span.
