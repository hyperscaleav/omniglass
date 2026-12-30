---
title: Variables
description: "Plaintext typed free values owned at one scope and resolved down the cascade: the directory, create, and edit."
sidebar:
  order: 202
---

A **variable** is the plaintext sibling of a [secret](/admin-guide/values/secrets/): a typed free
value (a macro), owned at one scope and resolved down the [cascade](/concepts/values/cascade/) the
same way, but shown in the clear because it is not sensitive. The model underneath is [config
and credentials](/concepts/values/variables/).

**Values > Variables** (with `variable:read`) lists the
[variables](/concepts/values/variables/) you may read. Each row shows its name under its **label** where it has one, a
**type badge** (`string`, `int`, `float`, `bool`, `json`), a **scope** label (Platform, or the
location / system / component it attaches to), and the **value in the clear** (no mask, no reveal).
The list reads in label order, with the variables that carry none at the end, and a variable with no
label reads as its name exactly.

::screenshot{#variables}

What you see follows your grant, the same way as on [secrets](/admin-guide/values/secrets/):

| Your grant | You see the variables set on |
|---|---|
| Everything | every location, system and component, and the platform |
| A location | that location and the locations below it |
| A system | that system and the systems below it |
| A component | that component and the components below it |

A location grant does not list the variables set on the systems and components placed there, and you
cannot create one on them. **New variable** still offers those tiers, and saving is refused. To give
everything at a location one value, set it on the location.

- **New variable** (with `variable:create`) opens a create **drawer**: give it a **name** (lowercase
  letters, digits, and hyphens, no dots and no underscores, unique per owner, and what the cascade
  resolves by), pick a **type** and
  a **scope**, choose the entity from the shared tree picker, then enter the value in a
  **type-aware editor** (a number input, a toggle for a bool, a textarea for json). A **platform**
  variable is install-wide, so it needs `variable:create` and `platform:create` from a grant over the
  whole install. `variable:create` is on the **operator** role; `platform:*` starts at **admin**.
  Without them the **Platform** scope is not offered at all, and the form says what is missing.
- Pick a row to open its **detail blade**. The footer **Edit** pencil (with `variable:update`, also an
  operator permission) opens the type-aware value editor; **Delete** (with `variable:delete`, admin and
  owner) sits behind a confirm. On a **Platform** row both also need the matching `platform:<action>`,
  from a grant over the whole install; otherwise the blade is read-only with a note naming what is missing.

The browser holds whole numbers exactly only from -9007199254740991 to 9007199254740991. The console
will not send a larger one, in an `int` value or anywhere inside a `json` value, and says so. Digits
inside quotes are text, so keep a long ID as `"99999999999999999999"`. The same limit holds in the
other console fields that take a whole number, such as a property value or a contract default.

A rule's criteria may read a number variable (`int` or `float`) by name, `var["max-temperature"]`
([reading a variable](/concepts/rules/expressions/#reading-a-variable)), `int` and `float` only (tracked
in [#3294](https://github.com/hyperscaleav/omniglass/issues/3294)). Saving a variable a rule reads evaluates
the components under its owner whose rules read it again at once, and marks the systems under it due for
the next tick. Its last row cannot be deleted while a rule reads it, on its own or with its owner, nor a
row of another type created under its name: each is refused (409) naming the rules you may read.

From the CLI the same surface is `omniglass variable list` / `create` / `update` / `delete` (see the
[CLI reference](/reference/cli/)), each taking the variable by name, or by `<owner>/<name>` where the
cascade has it at more than one owner (`omniglass variable update '$platform/poll-interval' --value 60`).
