---
title: "An approved omnibot call runs at most once when its transcript fails to store (#2132)"
date: 2026-12-02
refs: [2132]
---

A server run executed an approved write and only then stored the result. If that store failed, the
conversation still read as waiting on the call and the run's claim was released, so a later resume
could run the write a second time. The run now takes the call first: under its claim, in one
transaction and with an audit row, the pending call is cleared before the tool runs. A failed store
afterwards leaves a conversation that no longer waits on the call, and a resume of it is a 409 that
reaches no tool. A decline runs nothing, so it is only checked and the call keeps waiting until its
decline is stored.
A conversation whose spent call never stored its result is not stuck: the next prompt answers the open
call as interrupted (outcome unknown) and goes on, and a run that took a call but could not reach its tools
gives it back, still waiting (#2972).
