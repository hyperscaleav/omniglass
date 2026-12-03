---
title: "A collection-failed event names its driver in full (#3073)"
date: 2026-12-03
refs: [3073]
---

The lab's kestrel camera has the password `kestrel`, and the outpost masks every task's secret
values out of what it publishes, so a failed poll read `driver poll [redacted]-gaze-api/camera`
and an operator could not tell which driver failed. The outpost now tells the masking pass the
task's own driver name (`redact.SecretsKeeping`): an occurrence of a secret that sits strictly
inside that name is left alone, every other echo of the secret is still masked, and a secret
that equals, contains or overlaps the name is masked whole. Component text never joins the keep list,
only the name the outpost wrote.
