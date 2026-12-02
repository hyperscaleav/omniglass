---
title: "The CLI prints an error body to stderr (#2921)"
date: 2026-12-02
refs: [2921]
---

A generated command used to print the server's body to stdout whatever the status, so a pipeline
like `omniglass system get x | jq .id` on a missing system read the error document as data and
yielded `null`. A non-2xx body now goes to stderr, ahead of the one-line `error:` summary, and
stdout stays empty; a 2xx is unchanged and the exit status is the same. The demo tapes that read a
refusal's `detail` now capture stderr, and the [CLI page](/developer/cli/#connecting) shows how.
