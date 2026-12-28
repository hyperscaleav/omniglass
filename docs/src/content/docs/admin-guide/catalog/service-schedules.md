---
title: Service schedules
description: "The Service Schedules catalog: named hours a location or a system is in service, with a time zone and the dates that differ, and how to assign one so everything below it follows."
sidebar:
  order: 309
---

Not every system is meant to work all the time. A lecture hall's sound system is in service on
weekdays from seven to six. A building's fire panel is in service around the clock. A **service
schedule** is the record of those hours, so Omniglass can tell the hours a thing is meant to
work from the hours it is not.

**Catalog, under Locations: Service schedules** (`/service-schedules`, with `service_schedule:read`,
covered by every viewer's `*:read` floor) is the list of them.

## What a schedule holds

- **A time zone.** The hours are read on the clock in that zone, such as `America/Denver`, so daylight
  saving follows the zone. A schedule for a site in another zone is its own schedule.
- **Open hours for each weekday.** Each day has any number of hours, such as `07:00` to `12:00` and
  `13:00` to `18:00`, in 24-hour time. A day with none is closed. End hours at `24:00` for the end of
  the day. Hours that run past midnight are two sets: one ending at `24:00` and one starting at
  `00:00` the next day.
- **Exceptions.** A date with no hours is closed all day (a holiday). A date with hours uses them
  in place of its weekday's (open late for an event, or open on a day that is usually closed).

Omniglass ships one schedule, **Always**: open every hour of every day, in UTC. It is official, so it
cannot be edited or deleted.

## Make one

Click **New service schedule**, give it a name and a time zone, and add hours to each day it is open.
Add a date under **Exceptions** for a day that is not like its weekday. A form that
cannot be saved says why under the field. A name is lowercase letters, digits and hyphens.

A schedule is a catalog row, so it is created, edited and deleted with `service_schedule:create`,
`service_schedule:update` and `service_schedule:delete`, and each of those needs an all-scope grant:
one schedule reaches every location and system that uses it. A schedule that a platform, location or system is
assigned cannot be deleted. Renaming one carries every owner assigned it.

## Assign one

A schedule is assigned to the **platform**, to a **location**, or to a **system**. Everything beneath
the owner follows it, and the closest assignment wins:

1. The system itself.
2. The systems it sits inside, nearest first.
3. The location the system sits at, then the locations above it, nearest first.
4. The platform.

A component has no schedule of its own. It follows its primary system, all the way up that system's
chain. Only a component with no primary system uses the location it is placed at, so a component placed
away from its system is on the system's schedule, not its own location's.

A system inside another system with no location of its own follows the system around it, then that
system's location. A system with no location and no system around it follows the platform. A new install
starts with the platform on **Always**, so every system is on a schedule from the first day. The platform's
schedule can be replaced, never removed.

On a location or a system, **Configure** has a **Service schedule** section: it names the schedule that
applies with its hours and time zone, lists every assignment that reaches it with the winner first, and
lets you set or remove the assignment on this one. Hover the name to see where it was assigned.

The platform's schedule is on **Settings**, in its own **Service schedule** card. Anyone who can read the
platform sees it. Setting it needs `platform:update` with an all-scope grant.

Assigning needs the update permission on the owner (`location:update` or `system:update`, within your
scope), and the platform's needs `platform:update` with an all-scope grant. A person who can read a
location but not the one a schedule was assigned at still sees the schedule, and the owner is shown as
a location they cannot open, with no name.

## Over the API

The catalog is `GET`, `POST`, `PATCH` and `DELETE` on `/service-schedules`, addressed by namespace and
name like every catalog. An assignment is `PUT` and `DELETE` on `/locations/{name}/service-schedule` and
`/systems/{name}/service-schedule`, and `PUT` and `GET` on `/platform/service-schedule`. The schedule that
applies is `GET` on `/locations/{name}/effective-service-schedule`, `/systems/{name}/effective-service-schedule`
and `/components/{name}/effective-service-schedule`. The CLI has the same commands under
`omniglass service-schedule`, `location`, `system` and `platform`.

## Limits today

- Nothing reads the hours yet. Health and alarms behave the same whether a system is in service or
  not. Uptime does not count open hours, so the schedule is shown on **Configure** and not beside Uptime
  on **Overview**. It returns to **Overview** with the KPIs in
  [#3331](https://github.com/hyperscaleav/omniglass/issues/3331).
- A schedule holds weekdays and single dates. A rule such as "the first Monday of the month" and an
  imported calendar are not supported.
