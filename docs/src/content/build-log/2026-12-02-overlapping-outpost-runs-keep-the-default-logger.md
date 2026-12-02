---
title: "Overlapping outpost runs no longer leave a dead sink as the default logger (#2953)"
date: 2026-12-02
refs: [2953]
---

`outpost.Run` installs its self-log sink as the process default `slog` logger (ADR-0066) and used to restore
the default it found on entry. Two runs in one process that returned in install order left the first run's
sink, closed over a dead outpost, as the default. The install now goes through a small registry: the default
in place before the first install is kept, a returning run takes itself out of the live set and moves the
default only if it is still that run's own logger, and the last run out puts the original back. Chosen over a
bare "restore only if still mine" check, which would strand the default on a dead logger when the newest run
returns first. ADR-0066's decision that the self-log rides the process default is unchanged.
