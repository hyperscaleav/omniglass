---
title: "A run that failed fails its command"
date: 2026-12-29
status: Accepted
summary: "An execution error fails any command at once, whatever its value reads, because a matching reading says nothing about a run that failed. The one exception is a command whose answer was lost: nobody knows whether it ran, so what is observed still decides it."
refs: [4253, 2877, 1630]
---

- **Date:** 2026-12-29 | **Status:** Accepted | **Pages:** [commands](/concepts/telemetry/commands/)
- **Decision:** when an outpost reports that running a command failed, the command is `failed` with
  that error as its reason. This covers a refused connection, a component that answered no, a command
  the outpost could not send and one that could not be built. An outpost says when a command may have run and
  no answer says so (none came, a gateway answered 504, a success was too long to read), and on that report alone the server leaves a command that sets a value to
  be judged on what is observed.
- **Context:** an outlet already on was sent `on`, the send was refused, and the command still read
  `settled` on the old matching value. Treating every error as failed was rejected: a lost answer may
  hide a command that worked. Holding a refused command until its window closed was rejected: nothing
  that could arrive would change the answer. A command on an outlet the reads no longer find, which
  the component refuses, now fails where it used to time out
  ([ADR-2877](/developer/architecture/decisions/adr-2877/) point 9).
