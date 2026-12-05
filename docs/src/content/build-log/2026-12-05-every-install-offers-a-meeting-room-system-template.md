---
title: "Every install offers a Meeting Room system template, its slots empty (#3284)"
date: 2026-12-05
refs: [3284, 3250]
---

A system template may now leave a slot empty: a fill of `{}` lands the system built to its standard
with no component in that slot, understaffed by its quorum until the operator fills it, exactly as a
real system missing gear reads (ADR-3284). A slot left out of the template is still refused at load,
and a slot filled with a product the standard cannot take still refuses the create. The shipped
catalog gains the **Simple Meeting Room** standard (a display and a video bar) and the **Meeting
Room** system template built to it with both slots empty, so a non-lab install offers a system
template on the boot seed alone. The lab's Meeting Room 55 and Digital Sign 55 system templates
retire; its floor of meeting rooms uses Meeting Room, and the start-from-template walkthrough picks
it. The console's template preview marks an empty slot **Empty** and the start form asks for no
address when nothing lands to attach. `TestTheShippedMeetingRoomPlansOnTheBootSeedAlone`,
`TestPlanSystemLeavesADeclaredEmptySlotEmpty` and
`TestANonLabServerStartsTheMeetingRoomOnTheBootSeedAlone` pin it.
