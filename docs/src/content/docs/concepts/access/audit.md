---
title: Audit trail
description: "How the audit log is built: the who-did-what record, written once in the same transaction as the change it describes."
sidebar:
  order: 702
---

The audit log answers "who changed this, and to what?": every mutation is recorded once, at the
source. To read it, see [the admin Audit page](/admin-guide/access/audit/).

## The model

`audit_log` is ground truth, not derived: one row per mutation, carrying `actor`, `verb`, `resource`,
`resource_id` and the `old` and `new` images.

- **Written in the same transaction.** Every API write emits its row in the transaction that makes the
  change, in the storage layer, so it cannot be forgotten or bypassed.
- **It records people, not the evaluator.** An alarm the rule evaluator opens or clears on its own
  writes no audit row: the alarm and its fired and cleared events already record it
  ([ADR-3357](/developer/architecture/decisions/adr-3357/)). Every alarm change a person makes still does.
- **`resource_id` is the primary key, never the name.** A named entity is addressable by uuid or by a
  renameable handle, so recording whichever the caller used would give one entity two audit keys. The
  name at the time is in the images, a point-in-time snapshot rather than a key. A guard fails on a
  `writeAuditRes` argument that is not primary-key shaped.
- **A row outlives its subject.** `resource_id` is text and never a foreign key. An update carries the
  moved fields in both images and enough of the subject to name it; a delete carries the whole subject
  in `old`. Images are read under the row's lock, so they are the state the write replaced. Where there is no row to lock, an advisory lock stands in: an append-only series (property values) has no single row, and a create-or-update path (settings) may not have its row yet. A secret's
  image is its metadata and a digest of the sealed value, never the plaintext, and the password verbs
  carry no field images.
- **The actor** is a person, machine user or outpost, resolved by the [Storage Gateway](/developer/architecture/storage/#the-storage-gateway-and-tiering), the one layer every database read and write passes through, to its identifier and
  snapshotted on the row (`actor_username`), so the trail stays attributable after the actor is purged
  ([ADR-0110](/developer/architecture/decisions/adr-0110/)).
  An impersonated action records both actors.
- **How it arrived rides beside the actor.** A row carries `channel` and `client`: an
  [MCP](/developer/architecture/api/#also-an-mcp-surface) call reads `channel = 'mcp'` with the client the caller
  declared, and an [omnibot](/developer/architecture/ai/) run reads `omnibot`, stamped from the credential and
  never claimed by the caller.
- **An agent token names its agent.** A row written with an
  [agent token](/concepts/access/identity-access/#agent-tokens) carries `agent` beside the person, on
  every channel.
- **A token is audited.** Minting and revoking write rows carrying the prefix, purpose and expiry,
  never the token or its hash.

## The second write lane

Login and logout run on read paths with no transaction, so they emit through a standalone seam under
`resource = 'auth'`, with the verbs `login`, `logout`, `login_failed`, `login_denied`, `login_locked`
and `revoke_session`, and `agent_refused` when the install's agent policy refuses an agent's call.

## Reads

Every read of secret material writes a row, with distinct `reveal` and `copy` verbs, and that subset
cannot be filtered away. Other reads are not audited.

`GET /audit-log` is gated by `audit:read:admin`, out of a wildcard's reach, so only admin and owner
see it. The log is one record for the whole fleet, so the grant that carries the permission must cover the whole
fleet too: an admin of one location gets a 403. Rows return newest first, filterable by `resource`, `verb`, `agent`, `channel` and `client`,
paged backward with `before` and `limit` (default 100, at most 500). Redaction is the write side's:
the read passes images through verbatim.

A rule audits under its catalog's name: `component_event_rule`, `system_event_rule`,
`component_calc_rule` or `system_calc_rule`, and a binding under the catalog's name and `_binding`
(`component_event_rule_binding`). Rows written before a rule kind took its catalog's name keep the
name they were written under: `"event_rule"`, `event_rule_binding`, `"standard_rule"` and, for both
calc tiers, `"calc_rule"`. The `resource` filter takes the
current name or a retired one and matches the kind's rows under both, and every row carries
`current_resource`, the name its kind goes by now, so a rule's history reads as one list across the
rename. An old `"calc_rule"` row reads as the tier its image's `OwnerKind` names.

Two more kinds took a new name when a membership became a relationship and a slot assignment became
a fill: rows written as `system_member` now read as `relationship`, and rows written as
`system_slot_assignment` read as `slot_fill`. Since `relationship` holds every kind of relationship,
a `system_member` filter returns the manages and schedules rows too, not only memberships.

## Retention and integrity

Audit is append-only by construction.

:::caution[Open question]
Tamper evidence (a hash chain or signed audit) for high-assurance installs.
:::

## Limits today

- **Reads are not audited.** Only a read of secret material writes a row; there is no toggle to audit ordinary reads, per resource or by verbosity. Tracked in [#526](https://github.com/hyperscaleav/omniglass/issues/526).
- **No retention.** Nothing ages `audit_log` out, and it is not time-partitioned, so no window drops a partition. Nothing reads operator transitions and config changes from the trail (backtest, reconcile, the alarm projection of ack and snooze). Tracked in [#526](https://github.com/hyperscaleav/omniglass/issues/526).
