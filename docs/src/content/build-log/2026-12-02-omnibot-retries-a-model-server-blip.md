---
title: "An omnibot run retries a model-server blip instead of stopping (#2285)"
date: 2026-12-02
refs: [2285]
---

One 5xx from the model server ended a whole run: a triage that had made eleven tool calls was thrown
away when its twelfth model call got a 500. The OpenAI-compatible adapter now retries a 429, 500, 502,
503 or 504 and a dropped connection, up to four attempts with a growing, jittered wait (a server's
`Retry-After` sets the wait, capped at 30 seconds), and stops waiting the moment the run is cancelled.
A refused key or a bad request (400, 401, 403) is returned at once. When the attempts run out the error
names how many were made. The wait is injected, so the tests do not sleep.
