---
title: "A lab page no longer jumps when its banner arrives (#1973)"
date: 2026-12-02
refs: [1973]
---

The probe reported a cumulative layout shift of 0.107 on the fix-a-refused-probe walkthrough, over
the 0.1 budget. Recorded on a lab with each layout-shift entry's sources, the walkthrough read 0.077,
0.205 and 0.077 on three fresh labs. In every run the first shift was the same: 0.0187 at about
250 ms, the whole shell moving down 24 px as the lab banner was inserted above a screen already
drawn, on every page of a lab. `AppRoot` now draws the routed screen only once the auth status its
banner reads has settled, so the strip and the screen arrive in one frame (a failed read still lets
the screen in, with no strip). The test is in `AppRoot.test.tsx`; on three fresh labs the 0.0187 entry
is gone. The rest of the walkthrough's shift is not loading: it is the page changing under someone
watching a refusal lift, when the notice leaves and two more metrics begin to report in a grid that
sits above the fold. That is still over the budget on some runs and is not fixed here.
