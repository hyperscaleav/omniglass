---
title: "The endpoint observation tells a credential-free challenge from a refused credential (#2867)"
date: 2026-12-02
refs: [2867, 1113, 1639]
---

A simulated endpoint counted every HTTP 401 and 403 as `refused`, so the outpost's credential-free
reachability probe (a `GET /` with no credential, by design) landed there beside real credential
failures: at corporate 300 systems, 10,316 of 21,352 requests read refused though no poll was turned
down. The observation now has a fifth settled outcome, `challenged`, for a 401 or 403 to a request
that carried none of the credential the face's auth mode reads (`Authorization` for basic, bearer,
token and digest, the named header, the query key, the session cookie), and for a digest's stale
nonce. `refused` keeps the requests that carried the credential and were turned down, so a credential
regression is no longer buried under expected challenges. The same rule fixes
`HTTPCredentialRefusals`, which looked only at `Authorization` and never saw a wrong header key. The
counter rides the observation counters, the closed loop's reconcile and summary (the reply counts
include it), and the lab's endpoint table and samples JSON.
