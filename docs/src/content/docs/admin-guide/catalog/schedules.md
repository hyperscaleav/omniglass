---
title: Schedules
description: "The Schedules catalog: named hours with a time zone and the dates that differ, and the service hours that pick one for the platform, a location or a system."
sidebar:
  order: 309
---

A **schedule** is a named set of hours: a time zone, the hours of each weekday and the dates that
differ. "Office hours, Monday to Wednesday, 8 to 5" is one schedule, made once and used wherever it
fits. A schedule says nothing about what it is for. Each use picks one and says what it does with it.

Today there is one use. A location, a system or the platform has **service hours**: the schedule it is
meant to be in service by. A lecture hall's sound system is in service on weekdays from seven to six; a
building's fire panel is in service around the clock. Service hours tell Omniglass the hours a thing is
meant to work from the hours it is not.

**Catalog, under Time: Schedules** (`/schedules`, with `schedule:read`, covered by every viewer's
`*:read` floor) is the list of them. The word is not the schedules relationship type, which places a
booking service's calendar records on a system (see [Relationships](/concepts/fleet/relationships/)).

## What a schedule holds

- **A time zone.** The hours are read on the clock in that zone, such as `America/Denver`, so daylight
  saving follows the zone. A schedule for a site in another zone is its own schedule.
- **Hours for each weekday.** Each day has any number of hours, such as `07:00` to `12:00` and
  `13:00` to `18:00`, in 24-hour time. A day with none shows **No hours**. End hours at `24:00` for the
  end of the day. Hours that run past midnight are two sets: one ending at `24:00` and one starting at
  `00:00` the next day.
- **Exceptions.** A date with no hours has none all day (a holiday). A date with hours uses them
  in place of its weekday's (other hours for an event, or hours on a day that usually has none).

Omniglass ships one schedule, **Always**: every hour of every day, in UTC. It is official, so it
cannot be edited or deleted.

## Make one

Click **New schedule**, give it a name and a time zone, and add hours to each day that has them.
Add a date under **Exceptions** for a day that is not like its weekday. A form that
cannot be saved says why under the field. A name is lowercase letters, digits and hyphens.

A schedule is a catalog row, so it is created, edited and deleted with `schedule:create`,
`schedule:update` and `schedule:delete`, and each of those needs a grant over everything:
one schedule can serve many uses. A schedule that service hours use cannot be deleted. Renaming
one carries every use of it.

## Service hours

The **platform**, a **location** and a **system** can each pick a schedule for their service hours.
Everything beneath the owner follows, and the closest one wins:

1. The system itself.
2. The systems it sits inside, nearest first.
3. The location the system sits at, then the locations above it, nearest first.
4. The platform.

A component has no service hours of its own. It follows its primary system, all the way up that system's
chain. Only a component with no primary system uses the location it is placed at, so a component placed
away from its system is on the system's service hours, not its own location's.

A system inside another system with no location of its own follows the system around it, then that
system's location. A system with no location and no system around it follows the platform. A new install
starts with the platform on **Always**, so every system has service hours from the first day. The
platform's can be replaced, never removed.

On a location or a system, **Configure** has a **Service hours** section: it names the schedule that
applies with its hours and time zone, lists every setting that reaches it with the winner first, and
lets you choose a schedule with **Set schedule**, or remove the one set on this owner. Hover the name to see
where it was set.

The platform's service hours are on **Settings**, in their own **Service hours** card. Seeing
it needs `platform:read` from a grant over the whole install. To change it, press **Edit**, choose a
schedule and press **Set schedule**. That needs `platform:update` from a grant over the whole install.

Setting service hours needs the update permission on the owner (`location:update` or `system:update`,
within your scope), and the platform's needs `platform:update` from a grant over the whole install. A person who can
read a location but not the one the service hours were set at still sees the schedule, and the owner is
shown as a location they cannot open, with no name.

## Over the API

The catalog is `GET`, `POST`, `PATCH` and `DELETE` on `/schedules`, addressed by namespace and
name like every catalog. Service hours are `PUT` and `DELETE` on `/locations/{name}/service-hours` and
`/systems/{name}/service-hours`, and `PUT` and `GET` on `/platform/service-hours`. The schedule that
applies is `GET` on `/locations/{name}/effective-service-hours`, `/systems/{name}/effective-service-hours`
and `/components/{name}/effective-service-hours`. The CLI has the same commands under
`omniglass schedule`, `location`, `system` and `platform`.

## Limits today

- Nothing reads the hours yet. Health and alarms behave the same whether a system is in service or
  not. Uptime does not count service hours, so they are shown on **Configure** and not beside Uptime
  on **Overview**. It returns to **Overview** with the KPIs in
  [#3331](https://github.com/hyperscaleav/omniglass/issues/3331).
- A schedule holds weekdays and single dates. A rule such as "the first Monday of the month" and an
  imported calendar are not supported.
