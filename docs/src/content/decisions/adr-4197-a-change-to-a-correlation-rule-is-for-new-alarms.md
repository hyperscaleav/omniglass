---
title: "A change to a correlation rule is for new alarms, unless a person includes the open ones"
date: 2026-12-30
status: Accepted
summary: "An operator's own correlation rule can narrow what it fits with an expression over values saved as each alarm opened. Every change to a rule is for the alarms that open after it. The open ones are taken in only by a person who may read every component and has seen a preview, and then exactly what it listed happens, or nothing."
refs: [4197, 4174, 4229, 3638, 3759]
---

- **Date:** 2026-12-30 | **Status:** Accepted | **Pages:** [rules and severity](/admin-guide/automation/rules/#correlation-rules), [alarms and actions](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms)
- **Decision:** (#4197)
  1. **An alarm goes by the rules it opened under.** Every write to the rules takes the next number of one counter,
     and an alarm keeps the number it opened at. When a rule that is on is changed, switched off or deleted, the
     rule as it was is kept in a table of earlier forms, with the numbers it was in force from and until. An open
     alarm that is evaluated again is asked by the forms that were in force when it opened. So it stays as it is
     after a restart, on every server, and through any number of changes to one rule. An earlier form is removed
     once no open alarm opened under it.
  2. **Open alarms are included by choice.** The person sends the mark of a preview of that very change. The
     server works out the outcome again as it writes. If the outcome is not what the mark stands for, or another
     write holds one of the alarms, nothing is changed and the person previews again. An alarm that people were
     told of once it came apart stands alone for good, so neither the preview nor the change moves it. The audit keeps
     how many alarms moved. A round that read the rules just before the change can group an alarm just after it. The
     sweep asks those again, at once and then 15 seconds, a minute and ten minutes after the change. A new rule has
     no mark: it is saved first.
  3. **Only a person who may read every component can include them.** Such a change can move alarms anywhere, and a
     person should not move an alarm they cannot see. This goes one step past the grant over the whole
     install that writing a rule already takes ([ADR-4229](/developer/architecture/decisions/adr-4229/)). Anyone
     who may write rules can still make the change for new alarms alone.
  4. **A preview leaves out what its reader may not open before any rule is asked.** No name, no count and no mark
     tells of it. So their preview can differ from what happens.
  5. **The preview and the change ask one function** (`correlate.Change`). It moves an alarm only where the rules before and
     after answer differently. An alarm the change says nothing about is not touched, even if its answer is out of date.
  6. **The values a `when` reads are saved as the alarm opens,** and only those that a rule in force can ask that alarm for.
     Nothing reads them live later. An alarm that opened before any such rule existed has none. For it a rule knows the
     type and the product, as they are now, and no value: a rule that reads a value does not fit it.
     An alarm whose first check failed (#4413) has none either. The check run again asks it by the rules it opened under,
     and does not read the values late.
     **Amended (#4578):** the lists of what a component powers and shares a network with are read live
     ([ADR-4578](/developer/architecture/decisions/adr-4578/)).
  7. **Any doubt means no link.** That is a value that is missing, not saved or reported by several parts, an expression that
     fails, or a round that has spent a second on expressions. The alarm stands alone and people are told.
  8. **A value reported by several parts must name one.** A rule is refused as it is saved when a component or a
     driver reports the value by several parts and none reports it as one. A key reported both ways is let through, since a
     battery is one value on a camera and two on a receiver. On the receiver the rule then does not fit. A writer who may not read every
     component is refused only by what the drivers say, since anything more would tell of a component they may not see.
  9. **An operator's own rules have no caps.** The architect ruled it on 2026-12-31: they are an advanced feature for
     administrators, and they can have results nobody meant. So any number of them may be on, one may put any number of
     alarms under one root, and any number of earlier forms may be kept. An own rule groups exactly as a shipped one
     does. What keeps this safe is that a rule starts off, that a preview shows what it would do, that the open
     alarms are included only by choice, and points 7 and 3.
  10. **A preview over closed alarms uses the connections of that moment,** from the history of connections. A host link
      keeps no history, so the preview says when a rule goes along one.
  11. **A rule has a `type` in place of the `cause` switch.** The architect ruled it on 2026-12-30. `caused_by` is the only
      one so far, and any other is refused by name. No release had the switch, so nothing reads the old key.
      **Amended (#4198):** `related_to` is now a second type
      ([ADR-4198](/developer/architecture/decisions/adr-4198/)).
- **Context:** a rule is one list for the whole platform, so one bad rule can silence many alarms at once. The architect
  ruled on 2026-12-30 that both ways of changing a rule, on and off, leave the open alarms alone.
- **Rejected:** a row for every version of a rule, with each alarm naming its version, since most changes happen while a
  rule is off and nothing would ever read those rows. A time in place of a counter, since servers' clocks differ and an alarm can open
  while a rule is being written. Reading the version of the rules as an alarm is inserted, since an alarm must open even
  when the tables of rules cannot be read. Applying as much of a preview as still fits, since nobody has seen that outcome. Caps on an operator's rules (how many are on, how many
  alarms go under one root, how many earlier forms are kept): the architect turned them down on 2026-12-31.
