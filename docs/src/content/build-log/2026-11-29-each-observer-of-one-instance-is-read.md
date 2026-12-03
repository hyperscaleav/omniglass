---
title: "Each observer of one instance is read beside the reduction (#2877)"
date: 2026-11-29
refs: [2877, 2885]
---

With plain driver values at the empty instance (ADR-2877 point 2), two endpoints reading one key are
two observers of one instance, and the owner-level reads show their reduction: the newest sample on
the metrics read, the worst case as a reconciliation's `is`. That hid what each observer saw. An
endpoint's poll rows lost a value whenever the other endpoint's reading was newer (the video bar's
https `audio` poll read one of two values), and the component's vitals lost the "latest of 2
endpoints" spread on those keys.

Where some instance has more than one live observer, the metrics read and the reconciliation now
also carry `observers`: each live observer's latest of each live instance, newest first, with
`instance`, `source`, `value`, `ts`, and `endpoint` (whether the source is one of the owner's own
endpoints). A key with one observer per instance carries none and reads as before. The endpoint page
reads its own observer's line, and the vitals spread over the observers of a one-instance key.

The catalog's reverse reads also skip a driver's nameless emits (a listener's log line), which had
thrown and left every metric and property drawer's "Used by" loading.
