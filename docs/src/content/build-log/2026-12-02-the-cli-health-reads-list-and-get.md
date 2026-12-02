---
title: "The CLI health reads list and get (#2324)"
date: 2026-12-02
refs: [2324]
---

`omniglass system health list` now reads every system's health in one call, and the per-item reads
are `omniglass system health get <name>`, `location health get <name>` and `component health get
<name>`. The generator had named a GET on a last segment that is no parameter a list, so the item
reads were `health list <name>` and the bulk read was the bare `system health`: an engineer who
guessed `list` met "accepts 1 arg(s), received 0". Four `nameOverride` entries in `cmd/cligen` fix
the spelling, the API routes and operation ids are unchanged, and the
[CLI page](/developer/cli/#connecting) shows how to list the systems that are not healthy. This
renames commands, so the PR carries `BREAKING CHANGE:`.
