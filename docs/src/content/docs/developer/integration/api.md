---
title: API
description: "Building against the Omniglass HTTP API: where its contract lives, how to call it, and the clients generated from it."
sidebar:
  order: 101
---

The API is the only way in. The console, the [CLI](/developer/integration/cli/), the [MCP server](/developer/integration/agents/)
and your own scripts all call the same HTTP routes, so each passes the same permission and scope
checks, and anything one can do another can.

## One source of truth

The routes are Go structs (Huma). From them `make gen` writes an OpenAPI 3.1 document, and from that
document the typed console client, the CLI commands, the MCP tools and the YAML JSONSchema. So there
is no hand-kept list of routes to drift from the code: the [API reference](/reference/api/) is the
rendered document, and a new route shows up in every client on the next generation.

## Calling it

Send a bearer token in the `Authorization` header. Mint your own with the console's Create token
action or `omniglass auth create-token`; the [CLI page](/developer/integration/cli/#authentication) covers the first
owner, and [agent tokens](/developer/integration/agents/#give-the-agent-a-token-of-its-own) are a narrower kind for
software acting on your behalf.

```sh
curl -H "Authorization: Bearer $OMNIGLASS_TOKEN" https://omniglass.example.com/api/v1/locations
```

Every route is gated by a `<resource>:<action>` permission, and every query a route runs is narrowed to
the scope your grants reach, so a token sees exactly what its user does.

## The shape of the contract

- **Resources and `:verb` methods.** Routes are AIP-style: a collection (`/locations`), an item by
  name or id, and a custom method after a colon for an action that is not a plain update.
- **Removal says what it keeps.** Each `DELETE` in the [reference](/reference/api/) is marked soft
  (the row is kept, marked removed) or hard, also as `x-removal` in the spec. Where a soft delete is
  offered back (today, users), `:undelete` restores it and `:purge` removes it permanently; the other
  soft deletes (an alarm clear, an instance end, a property clear) keep their history and are final.
  **BREAKING (#2916):** `POST /users/{id}:archive` and `:restore` are deprecated aliases of
  `DELETE /users/{id}` and `POST /users/{id}:undelete`, and `POST /component-types/{namespace}/{id}:restore` and
  `POST /location-types/{namespace}/{id}:restore` of their `:restoreDefaults`; each still works, marked
  `deprecated` and naming its replacement.
- **Batch creates.** `POST /locations:batchCreate`, `/systems:batchCreate` and `/components:batchCreate`
  each take a list of up to 1000 of the single create's own bodies under `requests`, run in order in one
  transaction, every row or none. `validate_only: true` runs the same transaction and rolls it back,
  answering 200 with what a write would create; a write answers 201 with a `batch_id` every audit row
  it wrote carries as `from_batch`. A refused row is answered as its single create answers it, led by
  `requests[3]: `. See [creating in batches](/developer/integration/cli/#creating-in-batches).
- **Test before you add.** `POST /components:test` runs a driver's polls against a device before any
  component or endpoint exists, through the outpost the new endpoint would take, and stores nothing.
  It takes the rights an add takes (`component:create` and `endpoint:create` at the location, and
  `secret:bind` on each secret it uses), so a script can check a device answers before it creates
  anything. See [data collection](/concepts/collection/#on-demand-validate-preview-and-run-a-poll-now).
- **Names address.** A resource you type the name of answers to it; the id it returns survives a rename.
- **Lists** filter and order, and the ones that can grow without bound page by cursor: `GET /components`, `/alarms` and `/audit-log`. `GET /components` takes `limit` (at most 1000, the default) and hands back a `next_page_token` to pass as `page_token`, in name order, with `total` counting every match, so a row created or removed between two pages neither repeats nor skips one. **BREAKING (#2942):** it used to return the whole fleet, and `limit=0` no longer means no cap.
- **Errors** are one `problem+json` envelope, with the field a 422 refused named.
- **Writes that add load are checked first.** Adding a system, binding a standard, attaching a driver
  or setting a product's driver answers with `capacity_warnings` when it takes a queue to its scale
  threshold (its measured target, or with none 80 percent of its forecast), and lands anyway. Only a configured
  [plan limit](/admin-guide/values/settings/#the-plan-limit) refuses, with a `409`. Read the live
  figures at `GET /platform/capacity` and ask what if at `POST /platform/capacity:size`; see
  [capacity](/concepts/platform/capacity/).
- **Writes** are audited, and long-running work returns an action you read back rather than holding the
  request open.

The full contract, with the reasoning behind each choice, is on the
[API architecture page](/developer/architecture/api/).

## Where to go next

- [The CLI](/developer/integration/cli/) for scripting without writing HTTP.
- [Agents and MCP](/developer/integration/agents/) to put an AI agent on the same API.
- [Contributing](/developer/contributing/) to change the API itself: a route starts as a test and a Huma
  struct, and `make gen` does the rest.
