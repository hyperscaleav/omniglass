---
title: "A service schedule is assigned to an owner and the closest one wins"
date: 2026-12-28
status: Accepted
summary: "A service schedule is a named catalog row holding a time zone, weekday hours and the dates that differ. It is assigned to the platform, a location or a system, and the closest assignment wins: the system, the systems around it, its location chain, then the platform, which starts on the built-in Always. One pure function turns a schedule into open time over a range."
refs: [4172, 3331]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [service schedules](/admin-guide/catalog/service-schedules/), [cascade](/concepts/values/cascade/)
- **Decision:** (#4172)
  1. **The words.** The row is a **service schedule**. The word "schedules" already names a relationship
     type (a booking service schedules a room), so the two are kept apart everywhere: the catalog, the
     routes, the permission and the console all say service schedule.
  2. **A catalog row, assigned to an owner.** A service schedule is a catalog row like a severity level:
     a name unique install-wide, a label, an official flag for the built-in **Always** (open every hour,
     UTC). It is assigned to the platform, a location or a system by one row per owner. A component has
     no assignment: it follows its primary system, and uses its own location only when it has no primary
     system.
  3. **The closest assignment wins.** The order is the system, the systems around it (nearest first), the
     location chain of the system's location (its own, else the nearest outer system's), then the
     platform. A system with no location and no outer system with an assignment follows the platform. A
     system inside another with its own assignment uses its own. The platform always has an assignment,
     seeded on first boot and never replaced by a reseed, so every system resolves.
  4. **Its own walk.** The walk is one query for this value. The variable cascade could not serve it:
     it starts from a component and gives a nested system with no location of its own no location chain.
  5. **Who may do what.** The catalog has its own `service_schedule` permissions and every write needs an
     all-scope grant, since one row reaches every owner that uses it. Assigning takes the owner's own
     `location:update` or `system:update` inside the grant's scope; the platform's takes `platform:update`
     with an all-scope grant. The effective read names an owner only to a reader who can open it.
  6. **One function for open time.** `servicehours` turns a schedule and a time range into the open
     intervals, in the schedule's zone. A time the clocks skip (spring forward) falls at the moment the
     clocks jump, and a time they repeat (fall back) takes its first occurrence. Bookings and
     maintenance can reuse it.
  7. **Nothing reads it yet.** Health and alarms do not change while a system is out of service. KPIs that
     count service hours are a later slice of #3331.
- **Context:** an availability figure that counts the hours a system is not meant to work is wrong, so
  the hours have to be a fact the platform holds. They are assigned at several levels (a campus, a
  building, one system), which is what the cascade already does for other values, and a nested system
  with no location needed an answer the existing cascade did not give. Keeping the function pure, with
  the clock and the zone data at the edge, lets a test pin each daylight saving and date rule.
