---
title: "One schedule, many uses, and the closest service hours win"
date: 2026-12-28
status: Accepted
summary: "A schedule is a named catalog row holding a time zone, weekday hours and the dates that differ, and says nothing about what it is for. Service hours are the first use: the platform, a location or a system picks a schedule, and the closest one wins. One pure function turns a schedule into time inside its hours over a range."
refs: [4172, 3331]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [schedules](/admin-guide/catalog/schedules/), [cascade](/concepts/values/cascade/)
- **Decision:** (#4172)
  1. **One schedule, many uses, each use says what it does with it.** The catalog row is a
     **schedule**: a time zone, hours for each weekday and exceptions by date. Nothing in its name,
     words or routes ties it to service. "Office hours, Monday to Wednesday 8 to 5" is made once.
     Maintenance, notifications and scheduled commands are meant to use the same shape later; none is
     built. What a location, a system or the platform has is its **service hours**, a field that picks
     a schedule.
  2. **The words.** The word "schedules" already names a relationship type (a booking schedules a
     room). The catalog says schedule and the field says service hours, and the relationship page and
     the glossary name the other one, so neither reads as the other.
  3. **A catalog row, picked by an owner.** A schedule is a catalog row like a severity level: a name
     unique install-wide, a label, an official flag for the built-in **Always** (every hour, UTC). The
     `service_hours` table holds one row per owner (the platform, a location or a system) with a
     `schedule_id`. A component has none: it follows its primary system, and uses its own location only
     when it has no primary system.
  4. **The closest service hours win.** The order is the system, the systems around it (nearest first),
     the location chain of the system's location (its own, else the nearest outer system's), then the
     platform. A system with no location and no outer system with service hours follows the platform. A
     system inside another with its own service hours uses its own. (**Amended (#4569):** nothing comes from the
     systems around it. The order is the system, then its own location chain, then the platform,
     [ADR-4569](/developer/architecture/decisions/adr-4569/).) The platform always has service
     hours, seeded on first boot and never replaced by a reseed, so every system resolves.
  5. **Its own walk.** The walk is one query for this value. The variable cascade could not serve it:
     it starts from a component and gives a nested system with no location of its own no location chain.
  6. **Who may do what.** The catalog has its own `schedule` permissions and every write needs an
     all-scope grant, since one row can serve many uses. Setting service hours takes the owner's own
     `location:update` or `system:update` inside the grant's scope; the platform's takes
     `platform:update` from a grant over the whole install, and reading it `platform:read` from one. The effective read names an owner only to a reader who
     can open it.
  7. **One function for time inside the hours.** `schedule` turns a schedule and a time range into the
     intervals inside its hours, in the schedule's zone. A time the clocks skip (spring forward) falls
     at the moment the clocks jump, and a time they repeat (fall back) takes its first occurrence.
  8. **Nothing reads it yet.** Health and alarms do not change while a system is out of service. KPIs
     that count service hours are a later slice of #3331. Overnight hours in one entry and one-time
     ranges are not built; hours past midnight are two sets.
- **Context:** an availability figure that counts the hours a system is not meant to work is wrong, so
  the hours have to be a fact the platform holds. They are set at several levels (a campus, a
  building, one system), which is what the cascade already does for other values, and a nested system
  with no location needed an answer the existing cascade did not give. Keeping the function pure, with
  the clock and the zone data at the edge, lets a test pin each daylight saving and date rule.
