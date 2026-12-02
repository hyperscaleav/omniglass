---
title: "simulation add-component names its outpost argument (#2267)"
date: 2026-12-02
refs: [2267]
---

The one positional of `omniglass simulation add-component`, `plan-component` and `add-system` is the outpost whose
simulator serves the device or system, but the help called it `<name>`, so an operator who typed the new
component's name there met a 404 that read as a missing outpost with no hint why. The three routes'
path parameter is now `{outpost}` in the Huma structs, so the generated help reads `add-component
<outpost>` and the [simulation page](/operator/simulation/#add-a-component) says the argument is the
outpost and the new component's name is `--name`. The wire path is unchanged (a path parameter's name
is not part of the URL), and the console's typed client follows the regenerated paths.
