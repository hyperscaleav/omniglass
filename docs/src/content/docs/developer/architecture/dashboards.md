---
title: Dashboards
description: "How a dashboard is stored: one versioned document of widgets, the queries they read by, and who may read or change it."
sidebar:
  order: 310.5
---

A dashboard is a saved answer to "what do I want to look at together". A person laying one out and an
agent writing one need to end up with the same thing, so a dashboard is a single document with a
published shape, and the API is the only way in. The document holds **widgets** (a chart, a list of
events), where each one sits, and the query each one reads by. It never holds a reading.

## The document

You can send it as JSON or as YAML. This one shows the temperature in one system and the events of
whichever system a person picks:

```yaml
schema_version: 1
name: system-health
label: System health
variables:
  - name: system
    label: System
    kind: system
    filter: { system_type: meeting }
widgets:
  - id: temperature
    type: metric-chart
    label: Temperature
    grid: { x: 0, y: 0, w: 12, h: 6 }
    binding:
      primitive: metric
      kind: component
      filter: { system: hq-boardroom }
      keys: [room-temperature]
      window_seconds: 86400
  - id: events
    type: event-list
    grid: { x: 12, y: 0, w: 12, h: 6 }
    variable: system
    binding: { primitive: event, kind: system }
```

- **`schema_version`** says which version of the format this is. The server reads version 1. It refuses
  any other before it looks at the rest, because a newer format may use the same fields differently.
- **A widget's `id`** is chosen by the writer and never changes, so a widget can be moved or edited
  without anything losing track of it.
- **`grid`** is its position on a grid 24 columns wide. **`stack_order`** says where it comes when
  there is only room for one column. Without it, widgets go top to bottom, then left to right.
  Widgets may overlap: the server checks the edges of the grid and not what else is there.
- **`binding`** is a [view binding](/developer/architecture/views/), the same query
  `POST /views:run` takes. Its time range may be left out for whoever runs it to fill in.
- **`variables`** are the choices a person makes at the top of a dashboard. A widget that names one
  takes what to read from it, so its binding gives only the kind. The value is always a list, even
  when only one may be picked. This is not a [variable](/concepts/values/variables/) of the
  fleet, which is a value written into text as `$var`.
- **`options`** are the settings of that type of widget. The server does not check what they mean, and
  gives every value back as it was sent, down to the last digit. The order of the keys may change.

YAML is read by the rules of [YAML 1.2](https://yaml.org/spec/1.2.2/#103-core-schema): `0123` is the
number 123, `yes` is a word, and a date stays as it was typed. Put quotes around a value that looks
like a number and is not one. An anchor or an alias (`&` and `*`) is refused with the line it is on,
because a few of them can turn a short file into a very large document.

The Go types in `internal/api/dashboard_document.go` are the source. `make gen` writes the JSON Schema
from them to `api/dashboard.schema.json`, so an editor or an agent can check a document without a
server, and a test fails when that file is out of date. The schema covers the shape. Only the server
can check that names are not used twice, that a widget ends inside the grid, that a binding would run,
that a widget fits its variable, and that the variables and widgets together stay under 1 MiB.

## Writing one

`POST /dashboards` creates one and `PATCH /dashboards/{namespace}/{name}` changes one. To change a
single widget, patch `/dashboards/{namespace}/{name}/widgets/{widget}` with only the fields that
change. The server takes the row's lock first, so two people changing two widgets at once both keep
their change. All three take YAML with `Content-Type: application/yaml`, and every answer is JSON.

To add or remove a widget, send the whole `widgets` list. That replaces what is stored, so it could
undo what somebody else did since you read it. Every dashboard has a **`revision`** that goes up with
each change. Send the one you read with the new list. If the dashboard has moved on, nothing is written
and the answer is a 409: read it again and make your change to that. Replacing `variables` works the
same way, and both need the `schema_version` they are written in.

A document that is not valid is a 422 that names the field of each problem, such as
`body.widgets[2].grid`. The shape is checked first, and the rest only once the shape is right, so
fixing one round can bring out another. The server checks that a binding is one a read would accept.
It does not check that the things it names exist.

## Who sees what

Dashboards are shared by the whole install, like the rest of the catalog. Anyone with
`dashboard:read` can open every one, and all roles have it. Changing one changes what everybody sees,
so a write needs its permission from a grant over the whole fleet: an operator may create and change
them, and an admin may also delete them. A dashboard Omniglass ships is read-only. Every write is in
the audit log.

Sharing a dashboard shares its questions and not the answers. The server hands every reader the same
document and runs no query for them. Each widget's binding is then run as the person looking, inside
their own [scope](/concepts/access/identity-access/): a chart of every component shows a person at one
site the components at that site, and a widget that names a component they cannot see is a 404. What
they can read is the name itself, if the writer typed one into the document.

## Limits today

- **No console page.** A dashboard can be written and read through the API and the CLI, and nothing draws it yet. Tracked in [#1833](https://github.com/hyperscaleav/omniglass/issues/1833).
- **Nothing fills in a variable.** The document says what a person may pick, and whoever runs a widget's binding puts the pick into `refs`. Tracked in [#1834](https://github.com/hyperscaleav/omniglass/issues/1834).
- **A widget's type and options are not checked.** There is no list of widget types yet. Tracked in [#1831](https://github.com/hyperscaleav/omniglass/issues/1831).
- **No dashboards ship with Omniglass.** `template_ref` can say where a copy came from, and there is nothing to copy yet. Tracked in [#1837](https://github.com/hyperscaleav/omniglass/issues/1837).
