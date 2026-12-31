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
- **Amended 2026-12-31 (#4494):** "what is observed decides it" left a command with no proof reading
  `failed`, or `settled` for a plain reboot. Such a command now ends in a status of its own,
  `sent-not-confirmed`: a lost answer with no reading, a lost reply where the reply decides, any clean
  or lost report on a command with nothing to read, a reply the server cannot process, and a render
  fault after an earlier delivery may have gone out. A refusal, and a command never sent, still fail. A
  lost answer with a reading that shows the value settles; one that only ever reads another value is
  `sent-not-confirmed` too, so a lost answer never reads `failed`. A good report with no reading still times out. So does a command an outpost took and never reported
  on, even when a reading shows another value: nobody knows that it was sent (ruled by the architect on
  #4494, replacing the `failed` of #4348's test). A status was chosen over a
  reason on `timed-out` or `failed` because rules, events and people read the status, and either one
  says something that is not known. This is a breaking change: a reboot the device accepted no longer
  reads `settled`. To have it read `settled`, the driver declares that its reply decides.
- **Limits:** a redelivery whose first copy never reached the outpost is treated the same way, so
  its real refusal is left to the reading. A 307 or 308 counts as a redirect, though such an answer
  says the request was not carried out. An older outpost's real refusal is left to the reading until
  it is updated; on a command with nothing to read it reads `sent-not-confirmed`.
- **Late answers:** before this decision a late error line was only noted. Now it decides an outcome,
  so a line connection (tcp, telnet, udp, websocket) remembers that an answer is owed, for twice the
  timeout, after any request that ends with none. A refusal that arrives meanwhile is still a refusal,
  but the command is left unanswered, with the component's words. Nothing is held, waited for or sent
  again, and what is owed ends only with time or a new connection. The outpost starts its fast reads
  for an unanswered command as for one that ran. A udp line sent more than once may be answered
  more than once, so it leaves one owed whatever came back. Holding the doubtful line and waiting for a second
  one was built and dropped: each rule it needed (which line pays which debt, when to stop waiting,
  which silent request to forget) failed a command that ran. A fresh connection per timeout was not
  used: it costs the sign-in and the pushes a held session carries, and a udp endpoint with a fixed
  listen port gets the same address back.
- **Late answer limits:** a component that always answers later than the endpoint's timeout has
  its answers slip by one for good, so a command that ran can read failed with its neighbour's
  refusal: the timeout must be longer than the component takes. While refusals keep coming (one
  refused poll every timeout is enough, and so is a poll it ignores), one lost answer keeps the doubt
  open until the connection is replaced, and a refused command whose value already matches reads
  done, as before this decision. A late success that reaches the next request is taken as its answer,
  as before. Both limits are [#4463](https://github.com/hyperscaleav/omniglass/issues/4463).
