---
title: "A run that failed fails its command"
date: 2026-12-29
status: Accepted
summary: "A command fails at once, whatever its value reads, when we know it did not run or the component said no. When nobody can know (no answer, a redirect, a 502 or 504, an oversize success, a repeat delivery the outpost does not remember, a refusal that may be an earlier line's, or an outpost too old to say), what is observed still decides it."
refs: [4253, 2877, 1630]
---

- **Date:** 2026-12-29 | **Status:** Accepted | **Pages:** [commands](/concepts/telemetry/commands/)
- **Decision:** a command is `failed` at once, with the outpost's error as its reason, only when we
  know it did not run or the component itself said no: a refused connection, a refusal in the answer
  (a plain 503 is one), a command the outpost did not send or could not build. When nobody can know,
  the outpost reports it unanswered and a command that sets a value is judged on what is observed:
  no answer came back; a redirect, a 502, a 504 or an oversize success; a failure on a delivery the
  outpost does not remember having held, since an earlier one may have run. The server marks a
  delivery it has made before, and applies the same rule to a render fault on one. A report that does
  not say (an outpost from an older patch release, which still works with the server) counts as
  unanswered when it carries an error.
- **Context:** an outlet already on was sent `on`, the send was refused, and the command still read
  `settled` on the old matching value. Treating every error as failed was rejected: a lost answer may
  hide a command that worked. Holding a refused command until its window closed was rejected: nothing
  that could arrive would change the answer. A command on an outlet the reads no longer find, which
  the component refuses, now fails where it used to time out
  ([ADR-2877](/developer/architecture/decisions/adr-2877/) point 9).
- **Limits:** a redelivery whose first copy never reached the outpost is treated the same way, so
  its real refusal is left to the reading. A 307 or 308 counts as a redirect, though such an answer
  says the request was not carried out. An older outpost's real refusal is left to the reading until
  it is updated.
- **Late answers:** before this decision a late error line was only noted. Now it decides an outcome,
  so a line connection (tcp, telnet, udp, websocket) remembers an answer owed by each line that heard
  nothing, for twice the timeout. The next line that could be it is held, and the exchange waits one
  more timeout for a second. With none, a held success is taken and a held refusal is unanswered, with
  the component's words; after that quiet nothing is owed, so one lost answer costs one exchange. A
  line that hears nothing twice running leaves nothing owed, so a poll the component ignores does not
  cast doubt on every command after it. A held line the driver declares terminal refuses the session
  whichever line drew it, and the command is left unanswered. A fresh connection per timeout was not used: it costs the
  sign-in and the pushes a held session carries, and a udp endpoint with a fixed listen port gets the
  late datagram on the new socket anyway.
- **Late answer limits:** an answer more than twice the timeout late is taken for a later line's. A
  late success is taken when the next line's own answer does not come within its two timeouts. A
  component that ignores a poll leaves the first refusal after it unanswered, and so does one that
  ignores it now and then, each time. On udp, the second answer to a re-sent command does not show
  that the first was a late poll's, so that poll, late again before it is next answered, can have its
  answer taken for the line behind it.