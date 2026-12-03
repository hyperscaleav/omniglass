---
title: "A lab restart meets a standing impairment on the first probe (#2469)"
date: 2026-12-02
refs: [2469, 2434]
---

A simulated component impaired before a lab restart no longer reads healthy once after it. The
simulator used to start serving a component and only then apply the stored impairment, so the
outpost's first probe could land in between: a standing `response-slow` alarm cleared and raised again
on every restart, and an unplugged component showed one poll of values. The arbiter now puts the
network the stored impairments resolve to in place over the whole fleet's addresses before the engine
binds any listener, so the first answer a component gives already carries its impairment.
