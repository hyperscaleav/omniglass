---
title: "Ping watches an endpoint while a refusal is held"
date: 2026-12-26
status: "Accepted"
summary: "While a refused snmp or udp endpoint is held, the outpost sends it nothing, so it read up for as long as the refusal held, even unplugged. Now ping decides: the endpoint reads down after two missed pings in a row, but only if ping has answered since the refusal began. A check that heard nothing does not move the time beside the answer. The refused request is never sent again because of ping. This changes ADR-0158, where a ping never gates."
refs: [4062, 4022, 4078, 2295]
---

- **Date:** 2026-12-26 | **Status:** Accepted | **Pages:** [collection](/concepts/collection/#a-held-refusal-is-watched-by-ping), [transports](/concepts/collection/transports/), [outposts](/concepts/collection/outposts/), [the driver spec](/developer/integration/driver-spec/), [outposts, the user guide](/user-guide/collection/outposts/)
- **Context:** when a component refuses an snmp community, the outpost stops sending it, since a device may lock
  the account or raise an alarm. Every snmp get carries the community, so nothing is sent at all. A udp request
  that drew a refusal is held the same way. The outpost read both as up, because a refusal is an answer (#2294),
  and stamped each check with the current time. So an unplugged component read up, seen seconds ago, for as long
  as the refusal held. [ADR-0158](/developer/architecture/decisions/adr-0158/) says a ping never gates, so nothing
  else could notice.
- **Decision:** (the architect's ruling of 2026-12-26, on #4062, #4022 and #4078)
  1. **Ping decides, in this one case.** While a refusal holds and nothing is sent, the endpoint stops reading up
     after two missed pings in a row, but only if ping has answered since the refusal began. A component that
     never answers ping is not called down by this rule. Everywhere else a ping is still only information.
  2. **A check that sent nothing and heard nothing changes nothing.** The time beside the answer stays the time
     that answer was given.
  3. **Ping never sends the refused request.** When ping answers again the endpoint reads up, held, as before.
     Only a changed endpoint or a retry ends the refusal.
  4. **One rule for both transports.** snmp and udp call one pure function, `judgeHeld`.
  5. **The reason says it.** The reading's reason becomes `held: auth since <ts>, and ping stopped answering at
     <ts>`, and the console says the same in words.
  6. **A restarted outpost starts over.** It knows the refusal but not the pings, so the last answer stands, with
     its old time, until a ping answers.
  7. **A planned reboot still holds the alarm.** A refused endpoint used to read up through a reboot. Now it can
     read down, from a lost ping, so the hold of [ADR-2927](/developer/architecture/decisions/adr-2927/) covers
     that down too.
- **What the rule misses:** an agent that stops while its component still answers ping reads up. So does a
  component that never answers ping, one that leaves after it refuses and before a ping answers, and one that
  left before a restarted outpost heard a ping. In the last three the time beside the answer stops moving. A
  network that starts to block ping during a refusal reads the endpoint down when the component is still there.
- **Next:** an SNMPv3 hello (#2295) asks the agent itself and carries no credential, so it can tell a stopped agent
  from a live one. The architect wants it. It is its own change.
- **Rejected:** sending the refused community again now and then, which is what the hold exists to stop. Reading the
  endpoint down as soon as it is refused, which was #2294's bug.
