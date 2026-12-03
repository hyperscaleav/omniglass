---
title: "The probe replays each walkthrough in its own browser, and a cut-off one is a failure (#3077)"
date: 2026-12-03
refs: [3077, 3054, 1404]
---

Five walkthroughs failed when the probe replayed all of them on one stack and passed when the
nightly recorded each alone. Replaying them on one lab found three causes, none of them in a
script. The probe played every walkthrough in one browser context, so the Explore tree
find-and-fix-a-location left expanded read "Collapse" to move-a-location, which waited for "Expand"
(step 2). snooze-an-alarm and triage-the-alarm-queue (step 3 and step 6) failed even alone: the probe
clicked "1 hour" with the pointer still on the Snooze button, whose tooltip covered the menu it had
just opened, and a click waits for its target to be uncovered; the recorder's cursor moves first,
which closes the tooltip. read-what-happened-on-the-timeline pauses four minutes in its setup with a
display unplugged, and the probe's test timeout counted only its steps, so the runner killed the test
mid-setup, nothing was recorded for it, and the setup ran on into the walkthroughs after it.
watch-an-impaired-device (step 11) did not fail in any replay here, alone or after the others, and
passed with the timeline's display left unplugged; its calm wait is the one the 60 s budget has
trouble with under load (#1726), and it is not claimed as fixed.

Each walkthrough now plays in a context of its own, started from the owner's sign-in; the replay
glides the pointer to a target before a click or hover; the test timeout is built from the setup too
(`probeTimeout`, `setupBudget` in `walkthroughlib.mjs`); and the digest reports a walkthrough that
was visited and never finished as failed. `make probe-replay` is the one-stack replay as a gate: it
runs the probe and exits 1, naming each, when any walkthrough failed or never finished.
