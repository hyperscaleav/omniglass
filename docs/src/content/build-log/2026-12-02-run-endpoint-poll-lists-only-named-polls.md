---
title: "Run-endpoint-poll lists only the polls an operator can run (#2477)"
date: 2026-12-02
refs: [2477]
---

Asking an endpoint to run a poll it does not have answered with a list that began with a blank name
(`its polls are , identity`), because the endpoint's reachability probe is a poll-mode task with no
function and was counted as a poll. The probe is no longer listed, and a blank poll name no longer
matches it: the answer names only the endpoint's named polls.
