---
title: "A dashboard is one shared, versioned document that stores queries and never data"
date: 2026-12-28
status: Accepted
summary: "A dashboard is a catalog row holding one versioned document: variables and widgets, each widget with the view binding it reads by. It is shared by the whole install. Every role reads every dashboard; writing one takes an all-scope grant, operators to create and update and admins to delete. The server stores a widget's query and never runs it for a reader: each person runs it in their own scope. JSON or YAML goes in, JSON comes out, and the JSON Schema is generated from the Go types."
refs: [1829, 1826, 1830, 1834, 1837, 318, 2051]
---

- **Date:** 2026-12-28 | **Status:** Accepted | **Pages:** [dashboards](/developer/architecture/dashboards/), [views](/developer/architecture/views/), [API](/developer/architecture/api/)
- **Decision:**
  1. **A catalog row.** A dashboard is keyed by namespace and name like every catalog row ([ADR-0318](/developer/architecture/decisions/adr-0318/)): `builtin` for one Omniglass ships, `local` for one made here. It is created, read, changed, deleted and audited the same way.
  2. **Who reads and who writes.** `dashboard:read` is on the viewer floor and takes no scope, as a rule or a notification type does. A write takes `dashboard:create`, `dashboard:update` or `dashboard:delete` from an all-scope grant, as writing a rule does, because it changes what everybody sees. Operators create and update. Deleting stays with admins, as it does for a notification type.
  3. **The query is stored and the answer is not.** A widget holds a view binding ([ADR-1830](/developer/architecture/decisions/adr-1830/)) exactly as `POST /views:run` takes it. No dashboard route runs one. The person looking runs it, so their own scope decides what comes back, and the document needs no scope of its own. The server does not look up what a binding names. If it did, a writer could learn whether something out of their reach exists.
  4. **A name the writer typed is visible to every reader.** A binding or a variable may name a component, and a reader who cannot see that component can still read its name in the document. They get nothing else about it.
  5. **One version number.** `schema_version` is checked before anything else, and an unknown one is refused alone. A change that an older document would not survive takes the next number. A server refuses to change a row written in a version it does not know, since it could only write back the part it can read, and a list of widgets or variables sent on its own has to say its version.
  6. **A variable fills in a binding.** A widget names a `variable` beside its binding, and the binding then gives a kind and no refs or filter. A variable picks a `component` or a `system`, the two kinds a binding reads.
  7. **YAML is a way in.** These routes turn YAML into JSON before anything is checked, so both are held to one schema and refused at the same field. Answers are always JSON. Values are read by the core schema of YAML 1.2, so `0123` is 123, `yes` is text, and a date stays the text it was typed as. Anchors, aliases and tags JSON has no value for (`!!binary`) are refused with their line: a few aliases to one long value turn a small body into a very large one.
  8. **A saved list says what it was made from.** Every row has a `revision` that goes up with each write. Replacing `widgets` or `variables` takes the revision the caller read, and a stale one is a 409 with nothing written. A patch of one widget needs none: it reads the row under its lock and changes only the fields it names. The assistant's conversations refuse a stale append the same way, by the last message the caller saw.
  9. **Options are kept by value.** A widget's `options` are stored as the JSON that was sent and never read into numbers, so a patch of one widget cannot round another's. A number may take 100 characters written out in full, because the database writes exponents out. One limit of 1 MiB on the variables and widgets holds for every write, so a dashboard cannot be grown past it one widget at a time.
- **Context:** The epic (#1826) wants a dashboard built once, by a person or an agent, and pointed at anything. Its first spec predates the namespaced catalog and today's words, so its fields follow the API instead: `schema_version`, `label` (not title), `kind` (not entityKind), `stack_order`, `template_ref`.
- **Not chosen:**
  - **Each person's own dashboards**, as a person's own action rules are. The epic is about building one and sharing it. A private one can be added later without changing the document.
  - **A dashboard owned at a location**, readable and writable inside that scope. It would let a site's operator build their own, and it needs a rule for a dashboard that points outside its owner. Nothing here prevents it later.
  - **Any operator may write**, as a notification type allows today, whatever their grant covers. An operator of one site could change the dashboard every site opens.
  - **The server resolves a dashboard's data for the reader.** It would be a second read path beside `/views:run`, with its own scope checks to keep right.
  - **A revision on every write.** Moving one widget would then fail whenever somebody else moved another, which is the case the widget route exists for.
  - **An `If-Match` header.** Nothing else in the API uses one, and a field can be named in the 422 that asks for it and set from the CLI.
  - **Refusing widgets that overlap.** Swapping two widgets one at a time puts one on the other for a moment.
