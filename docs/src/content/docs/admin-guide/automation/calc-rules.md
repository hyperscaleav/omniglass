---
title: Calc rules
description: "Writing a calc rule: the value it derives on each component or system, the inputs it reads and the aliases its expression uses for them, the expression that folds them into one value, what it writes, previewing it before saving, and reading what it last computed on each owner, from the console, the CLI, or the API."
sidebar:
  order: 402
---

**Catalog, under Actions: Calc rules** (with `rule:read`) is where a value is **derived from others**:
a component's slowest round trip from its endpoints, whether a component is busy from its call state and
occupancy, a system's average temperature from its members. A **calc rule** reads **inputs** on each
owner it is bound to, each by an **alias**, reduces them to one value with an **expression**, and writes
that as a **calculated** sample of its **output key**, naming the rule. The value then reads like any
other: it shows on a component's Telemetry and a system's data, linked back to the rule
("by calc rule rtt-worst"), and event rules judge it on a component like an observed sample. How it runs is on [calculations](/concepts/rules/calculations/).

Calc rules come in two catalogs by the tier they compute on: **component** rules, which compute on each
component over its own keys, and **system** rules, which compute on each system over its slot-bound
members. A rule computes only where a **binding** reaches it: a component rule is bound to a product or a
component, a system rule to a standard or a system, and a new rule is bound nowhere, so it computes
nothing until it is. Bind it from its blade, or on a product's, standard's, component's or system's
rules ([below](#bind-a-rule)).

Calc rules read like a catalog, as [event rules](/admin-guide/automation/rules/) do: any grant carrying
`rule:read` lists them all, with live counts over the owners you may read. **Writing** one is
fleet-wide, so **New rule**, Edit, Disable and Delete are offered on an all-scope grant only.

## Read the list

Each row is a rule: its name and label, what it
**reads** (each input's alias and key), its **reduce** (the expression, as code),
what it **writes** (the key, and beneath it the tier it derives on, a component or a system, and the
lane), and its **live** state: owners holding a value it computed, owners **pending** (an
input changed and the server's tick, about once a second, has not computed yet), owners it wrote nothing
for (**without inputs**: no value of an input, or a system with no members), and owners it **failed**
on. A rule whose stored reduce no longer compiles (an input key retyped) says so on its row. **All**,
**Component** and **System** above the list show one tier or both, the same filter as typing
`tier:system` (each moves the other), as on the Event rules page. The live counts and the **State**
heading cover only the owners you may read, so a number is shown only if you may read every component
and system.

Open a row for its blade: the rule's facts, its inputs, the reduce, and its **state** per
owner you can read, the owners that need a look first: those it **failed** on, then those **pending**,
then those it wrote nothing for, then those holding a value. For each, the value it last wrote and when,
at which version; what it found no value of; on a system, the members that held none (named when you can
read them, counted when you cannot); whether the owner is pending; and, for a system that has no
slot-bound members, since when (its last value stands, unsupported, until a member returns). The blade
lists the first twelve; **and N more** shows the rest. Its footer is every rule kind's: **Edit**,
**Delete** on the left, **Disable** / **Enable** under **More actions**.

A component rule and a system rule may share a name, one in each catalog: each row, blade, edit and
link reaches its own tier, a system rule's address carrying `system:` (`/calc-rules?open=system:local/room-mean`),
as a system event rule's does on the Event rules page.

## Write a rule

**New rule** opens the form:

- **Name** and **Label**, as for every catalog; the name is renameable later (Edit, the Name field).
- **Derives on**: each component, or each system from its **slot-bound members** (the components
  assigned to its slots). It picks the catalog the rule is created in, so it is fixed once created.
- **Reads**: one or more inputs, each a **key** (the property or metric it reads) and the **alias** the
  expression uses for it. Type in the key box to find a property or metric by its label, name or unit, the
  same box an event rule's **Reads** uses. Picking a key fills its alias from the key's name in snake_case
  (`tcp-connect-time` reads as `tcp_connect_time`); shorten it if you like (`tcp`, `call`). An alias is
  a letter or underscore, then letters, digits or underscores, at most 64 characters, not a word the
  expression language or the rule keeps for itself (a keyword, a function's name, `members`, `value`,
  `has`, `component`, `system`), and not one another input uses; the form says why as you type. `health`
  is never a plain input; a system rule may fold it over a window from the CLI or API
  ([system rules](/concepts/rules/calculations/#system-rules), [ADR-3171](/developer/architecture/decisions/adr-3171/)). The rule holds each key by its id, so renaming the key changes nothing here.
  An input may also name an **Instance**: one value of a key that has several on an owner, such as
  outlet 3 of a PDU's `outlet-state` (instance `3`). The alias is then that one value alone, and one
  key may be read at two instances as two inputs (`video` at `1`, `amp` at `3`). Empty reads every
  instance. The rule's row and blade show such an input as `outlet-state[3]`, and its state names it
  the same way when that instance has no value.
- **Reduce**: an expression over the aliases. **Each alias is the list of the input's current values**:
  one per endpoint or other instance on a component (a key reported once is a one-value list, as is an
  input held to one instance), every member's on a system. Fold a list into one value with `max`, `min`, `avg`, `sum`, `len` (how many),
  `majority` (the most common, a tie to the value that sorts first), `any` or `all` (over true or false
  values): `max(tcp)` is a component's slowest endpoint, `avg(temp)` a system's mean, and
  `any(call) || max(people) > 0` combines two inputs. On a system the expression also reads `members`,
  one record per member with `value.<alias>` and `has.<alias>`, so
  `count(members, .has.t && .value.t > 30)` counts members. It is the same code editor as an event rule's
  criteria: it completes the aliases, the functions and a member's fields as you write, and is checked
  as you type against exactly what the rule binds. **Start from** inserts a function with the cursor in
  its slot, ready for an alias. A name the expression uses that no input has as its alias is underlined,
  with **Bind it to a key**, which adds an input of that alias for you to choose the key of. A common
  mistake is said plainly with a fix a click away: `sum(members, .has.t) > 0` is refused on the `sum`
  ("sum adds numbers") with **Use count** beside it. An input the expression never names is a
  **warning** in amber: the rule still saves, and its blade carries the warning as a note.
- **Writes**: the property or metric it writes, found by typing the same way, whose type the reduce must yield. Not one a collection
  writes, and not one another enabled rule writes. To write a key that does not exist yet, **New metric**
  (a name, a label and a unit; its values are numbers) or **New property** (a name, a label and a data
  type) registers it from the drawer and selects it; a name the catalog refuses is said at its field.
  Beneath, the form states the binding: "Writes `tcp-worst` on each component. No other rule or collector
  may write it." The rule's blade says the same, and the metric's or property's own page names the rule
  that writes it ("Written by calc rule tcp-worst"), linked to it, as its row in the list does.
- **Enabled**.

A save can take a moment. If you type more while it runs, the drawer stays open after **Save rule**
with that text in it, and a notice says it is not saved yet. Press **Save rule** again to keep it. On
**Create rule** the drawer closes as usual, and the notice says that what you typed late was not saved.

If a save gets no answer, it may or may not have worked. Press **Save rule** again: it first reads
what is stored, so an old value you typed back is stored. If it cannot read, the drawer stays open
and says so.

**Preview**, at the foot of the drawer and on a saved rule's blade, computes the draft (or the saved
rule) now, with the same reduce the server runs, without saving or writing anything: at the point you
pick under **Preview at** (a product or component, a standard or system), else where it is bound, on
owners you can read. A [binding](#bind-a-rule) that sets its own reduce keeps it in the preview, as it
does after you save. It answers in the panel every rule kind's preview shares, a row per owner: the
value it would write there (**would write**, or **unchanged at** what it holds), the value it holds
now, and what it found no value of or skipped. A draft the server would refuse to
save (a cycle with another rule's output, a reduce that does not compile), or to bind where you preview
it (another enabled rule already writing the key on the owners that point reaches), is refused by the
preview with the same reason. The owners that already hold a value come first, then by
name, and a preview computes at most 200 owners and says so (those holding a value are never the ones
left out). An expression that can read one member's own value (an element of a list, a member's record)
is not previewed on a system with a member you cannot read; the preview says how many of its members are
out of your scope. One that folds each list whole, such as `avg(temp)`, is previewed there.

Saving a rule does not make it compute: a new rule is bound nowhere. Binding it marks every bound owner
that already holds one of its inputs, and the next tick writes its values.

The walkthrough below authors a component rule in one drawer: it picks the input key, registers the
metric the rule writes inline, writes the expression `max(tcp_connect_time)` (each component's slowest
TCP connect time), previews and saves it, and binds it to a product from its blade, where the blade
lists each of the product's components it computes on. On a component's Telemetry, the
derived value's menu leads back to the rule.

::walkthrough{#derive-a-value-with-a-calc-rule}

The next one writes a count of a component's slow endpoints as a `sum`, the most common first mistake:
the field explains it on the `sum`, links its code to the
[diagnostics table](/concepts/rules/expressions/#diagnostics-clear-messages-and-quick-fixes), and **Use
count** fixes it in one click before the rule is saved.

::walkthrough{#fix-an-expression-with-a-quick-fix}

## From the CLI and the API

| Console | CLI | API |
|---|---|---|
| List | `omniglass calc-rule list` | `GET /calc-rules` |
| Open a rule | `omniglass calc-rule get <name>` | `GET /calc-rules/{namespace}/{name}` |
| Its state | `omniglass calc-rule state list <name>` | `GET /calc-rules/{namespace}/{name}/state` |
| Preview | `omniglass calc-rule preview` | `POST /calc-rules:preview` |
| New rule | `omniglass calc-rule create` | `POST /calc-rules` |
| Edit, Disable, Enable | `omniglass calc-rule update <name>` | `PATCH /calc-rules/{namespace}/{name}` |
| Rename | `omniglass calc-rule rename <name> --name <new>` | `POST /calc-rules/{namespace}/{name}:rename` |
| Delete | `omniglass calc-rule delete <name>` | `DELETE /calc-rules/{namespace}/{name}` |
| A rule's blade, Bound to | `omniglass calc-rule binding list <name>` | `GET /calc-rules/{namespace}/{name}/bindings` |
| Bind, Bind a rule | `omniglass calc-rule binding create <name>` | `POST /calc-rules/{namespace}/{name}/bindings` |
| Override, Inherit, Disable here | `omniglass calc-rule binding update <name> <binding>` | `PATCH /calc-rules/{namespace}/{name}/bindings/{binding}` |
| Unbind, Unbind here | `omniglass calc-rule binding delete <name> <binding>` | `DELETE /calc-rules/{namespace}/{name}/bindings/{binding}` |

System rules are the same operations under `omniglass system-calc-rule` and `/system-calc-rules`. The
CLI's `--owner-kind` is gone: the catalog says the tier. A create may bind the new rule in the same
write, as every rule kind's create may: `--product` or `--component` on a component rule, `--standard`
or `--system` on a system rule, held to what the bind takes; a point the rule does not fit refuses the
create and leaves no rule. A rule reads back with the `variables` its reduce reads.

```sh
omniglass metric-type create --name rtt-worst --data-type float --unit ms --label "Worst RTT"
omniglass calc-rule create --name rtt-worst --label "Worst round trip" \
  --inputs '[{"alias":"rtt","key":"icmp-rtt-avg"}]' --reduce '{"expr":"max(rtt)"}' --output-key rtt-worst
omniglass calc-rule binding create rtt-worst --product generic-device
omniglass calc-rule state list rtt-worst --limit 20
```

### Bind a rule

A binding names the point the rule computes at, addressed as `product:<name>` or `component:<name>` (a
system rule: `standard:<name>` or `system:<name>`), or by uuid:

```sh
omniglass calc-rule binding create rtt-worst --product generic-device
omniglass calc-rule binding update rtt-worst product:generic-device --reduce '{"expr":"avg(rtt)"}'
omniglass calc-rule binding delete rtt-worst product:generic-device
```

- **Overrides.** A binding may override the rule's `enabled` and its `reduce` (the whole expression, over
  the rule's own inputs, yielding its output's type); `null` inherits the rule's again. The most specific
  binding wins field by field: the owner's own, then its product's or standard's, then the rule. Inputs
  and the output are the rule's alone. An owner reached twice computes once.
- **Fit.** A component rule's every input key must be one the product reports (its contract declares it,
  its driver emits it, a component calc rule derives it, or a probe lands it, where a key only some
  transports' probes land, such as `tcp-connect-time`, needs an endpoint on such a transport); a component
  binding also counts its own endpoints' drivers and the keys a component that manages it sends it. A system rule reading members' keys needs the standard (or the
  system) to declare slots. Otherwise a 422 names the key.
- **One writer.** Two enabled rules may write one key only if their bindings cannot meet on an owner:
  split the key by product (or standard) or by component (or system), never both. Otherwise a 422 names
  the other rule. To compute one owner differently, override the rule's reduce there.
- **Unbinding** drops the rule's state and pending work on owners no other binding reaches.
- **Permissions.** Binding takes `rule:read` plus the write permission of what it binds to. On one
  component or system that is `component:update` or `system:update` over it. On a product it is `product:update`
  and `component:update`, and on a standard `standard:update` and `system:update`, each on an all-scope grant. An overriding reduce on a system binding also takes
  `component:read` over every member. Every binding write is audited.

A product's, component's, standard's or system's calc rules read back as their bindings make them, each
field marked as from the rule or from a binding (`GET /products/{namespace}/{id}/calc-rules`,
`/components/{name}/calc-rules`, `/standards/{namespace}/{id}/system-calc-rules`,
`/systems/{name}/system-calc-rules`).

In the console, a calc rule's blade lists its bindings under **Bound to** and binds it to a product or
one component (a standard or one system, for a system rule) with **Bind**; a rule bound nowhere says
it computes nothing and offers the bind. A product's blade, a standard's **Rules** panel, a
component's **Configure** tab (**Details** when you may not change it) and a system's **Overview** list their **Calc rules** as they apply there, each field
(**Enabled**, **Reduce**) as it applies there, one set there marked **overridden here** and one
inherited from a product or standard naming it; with the entity's update
permission, **Override** sets the reduce here, **Inherit** hands it back, **Disable here** stops it here
alone, and **Bind a rule** binds a catalog rule here. The
[event rules page](/admin-guide/automation/rules/#bindings-and-overrides-in-the-console) walks the same
editor.

**Upgrading.** The selector a rule once carried is retired (a breaking change,
[ADR-3224](/developer/architecture/decisions/adr-3224/)): the upgrade splits rules
by tier, keeps their ids so a calculated sample still names its rule, and turns each selector into
bindings. A component rule's listed components become component bindings, its component types become
bindings on those types' products (subtypes included), and an empty selector becomes a binding on each
product the rule fits, the fit a bind checks (the product reports every input), and on each product
whose components already hold its output, so nothing it computed on stops. A system rule's listed
systems become system bindings, its system type a binding on each system of that type, and an empty
selector a binding on each standard that declares slots for its members (any, for a rule reading only
its own series) or whose systems hold its output, and on each system no such standard binding reaches
that has slots of its own or holds the output. A rule with an empty selector that neither fits nor
computed anywhere is left unbound: bind it where it should compute.

### Reduce with a variable

A reduce reads a variable down the owner's cascade (platform, location, system, component) as
`var["<name>"]`, as an event rule's criteria do ([reading a variable](/concepts/rules/expressions/#reading-a-variable)):
`max(temp) > var["max-temperature"]`. The name is checked where the rule computes, and writing it takes
`variable:read`. A variable write, or an owner moving, makes the owners recompute with no new sample; one
that is not a number on an owner leaves the rule writing nothing there, the reason in its state. `var` is
a name an input alias may not take.

### A rolling figure: an input over a time window

An input with `window_seconds` reads its key over the last that many seconds (1 to 3600) instead of
its current values: its alias is the list of the key's samples in the window, oldest first, each with
`value`, `at` (unix seconds) and `instance`, and `avg`, `max`, `min`, `sum`, `majority`, `any` and
`all` fold it by `value`. So a 5-minute rolling mean of a component's round trip is:

```sh
omniglass metric-type create --name rtt-5m --data-type float --unit ms --label "RTT, 5 minute mean"
omniglass calc-rule create --name rtt-5m \
  --inputs '[{"alias":"rtt","key":"icmp-rtt-avg","window_seconds":300}]' \
  --reduce '{"expr":"avg(rtt)"}' --output-key rtt-5m
```

The value moves as samples arrive and again as old ones leave the window, with no new sample needed;
a window left empty writes nothing and the rule's state names the input missing. A `window_seconds`
input is for component rules ([how they read](/concepts/rules/calculations/#windowed-inputs)). For a
calendar month, the last 30 days or a share of time in a state, fold the key over a standard window
instead, on a component or a system rule ([windows and folds](/concepts/rules/calculations/#windows-and-folds)).

## Limits today

- **Windowed inputs are written outside the console.** The console form does not show a window, so a windowed input is written from the CLI or the API. Tracked in [#1143](https://github.com/hyperscaleav/omniglass/issues/1143).
