---
title: "A docs walkthrough video may run up to 120 seconds"
date: 2026-12-26
status: Accepted
summary: "A docs walkthrough may run up to 120 seconds, not 60. A PR's story stays at 90 seconds, the video at 10 MB and the preview at 5 MB. A walkthrough still over 120 seconds is trimmed, keeping its meaning"
refs: [3996, 884, 3360]
---

- **Date:** 2026-12-26 | **Status:** Accepted | **Pages:** [demos](/contributing/demos/)
- **Decision:** (#3996, architect ruling, raising the 60 second limit ruled on #884.) A docs
  walkthrough may run up to 120 seconds (`MAX_SECONDS`). The other limits stay as they are: a PR's
  story runs up to 90 seconds, the video is under 10 MB and the animated preview under 5 MB. A
  walkthrough still over 120 seconds gets a small trim of captions or steps that keeps its meaning.
- **Context:** Captions now stay on screen long enough to read
  ([ADR-3360](/developer/architecture/decisions/adr-3360/)), so the same script makes a longer
  video than it did. The two calc rule walkthroughs replayed at 118.9 and 79.7 seconds and could
  not be recorded again, so their videos kept showing an old form. Rejected: cutting every long
  script to fit 60 seconds (it loses steps a learner needs), and holding captions for less time (a
  viewer could not read them).
