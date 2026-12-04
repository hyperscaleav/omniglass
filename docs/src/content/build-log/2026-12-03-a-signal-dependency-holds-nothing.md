---
title: "A signal dependency says a component's function depends on its upstream (#3099)"
date: 2026-12-03
refs: [3099, 2895]
---

`component_dependency` gains a fourth kind, `signal`, with a required `role` (`media`, `audio` or
`control`) refused on every other kind. A decoder on a video server, a speaker on an amplifier and a
touch panel on a control processor depend on their upstream's function, not its reachability, so a
signal edge holds nothing: no hold set and no upstream gate follows it. The dependency routes, CLI
and MCP carry the kind and its role, and the console's Dependencies card offers it with a role
picker and shows it as `Signal · media`. It is the first slice of #2895, whose correlation reads
every kind.
