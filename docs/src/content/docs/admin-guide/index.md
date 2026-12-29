---
title: Overview
description: "Setting Omniglass up for your organization: accounts, access, audit, secrets and variables, the catalog, and automation."
sidebar:
  order: 0
---

**For:** the people who configure Omniglass for everyone else: who can sign in and what they can
reach, what the fleet runs on, and what happens when something goes wrong.

**In this section:** users, roles, groups and grants; the audit trail; secrets, variables and files;
the platform settings; and the catalog, the shared vocabulary the fleet is described in. Running the fleet day to day is the [User Guide](/user-guide/)'s job,
and standing the platform up is the [Deployment Guide](/deployment/)'s.

## What makes someone an admin

Two checks run on every request, both in the app
([identity and access](/concepts/access/identity-access/)): a `<resource>:<action>` **permission** on
every route, and a **scope** the Storage Gateway adds to every query it applies to, so a grant at one
location reaches only that subtree. An administrator is simply a user whose grants carry the
admin-tier permissions (`user:*`, `role:read:admin`, `audit:read:admin`, `secret:*`, and so on). The
audit trail, the users and the user groups belong to the whole fleet, so only a role over the whole fleet opens
them. The surfaces render and refuse along exactly those grants: what an administrator sees is what they may
change.

## Two ways in, one API

- **The console.** Its **Admin** group holds Users, Roles, User groups, Audit, Approvals, Outposts, Platform health and Settings; Secrets,
  Variables and Files sit under **Values**, and the catalog has a **Catalog** group of its own. A page you have no read grant for is hidden and its route
  refused, so the console never paints a page you cannot use.
- **The CLI.** The same surfaces are generated commands on the [`omniglass` CLI](/developer/integration/cli/)
  (`user`, `user-group`, `secret`, `variable`, `setting` and the rest, all in the
  [CLI reference](/reference/cli/)), plus the trusted direct-database lane (`bootstrap`, `token`,
  `set-password`) that mints the very first owner before any server is running.

## The pages

- **[Users](/admin-guide/access/users/)**: creating a person, editing and renaming, the
  disable-archive-purge lifecycle, password reset, and profile pictures.
- **[Roles, groups, and grants](/admin-guide/access/roles/)**: the built-in roles, user groups as shared grant
  anchors, and the grant builder that assigns a role at a scope.
- **[The audit trail](/admin-guide/access/audit/)**: the read-only record of every privileged action and every
  sign-in, including who acted behind an impersonation.
- **[Approvals](/admin-guide/approvals/)**: the changes a person has to approve, such as the links a
  driver's match proposes, approved or rejected several at a time.
- **[Secrets](/admin-guide/values/secrets/)** and **[variables](/admin-guide/values/variables/)**: the credentials and config
  the fleet resolves down the [cascade](/concepts/values/cascade/), owned at a scope and resolved
  most-specific-wins onto a component, and the secret types that shape them.
- **[Files](/admin-guide/values/files/)**: the content kept with the fleet, uploads owned at a scope like the
  other values.
- **[Platform settings](/admin-guide/values/settings/)**: the install-wide namespaces, how long each kind of data
  is kept, and how often an endpoint reports on itself.

The catalog is the vocabulary everything else is described in. Most of it ships a starter set with
Omniglass and takes your own entries beside it; each page says which of its rows you may change:

- **[Location types](/admin-guide/catalog/location-types/)**: the kinds of place the location tree is built from,
  which parents each may sit under, and the properties each declares.
- **[Tags](/admin-guide/values/tags/)**: the governed tag keys, what each applies to, and whether it cascades.
- **[Products and vendors](/admin-guide/catalog/products/)**: the SKUs a component is, their component type, and
  the organizations behind them.
- **[Drivers](/admin-guide/catalog/drivers/)**: the catalog of how a device is talked to, attaching one to an
  endpoint, and checking a spec.
- **[Properties](/admin-guide/catalog/properties/)**, **[metrics](/admin-guide/catalog/metrics/)**, **[events](/admin-guide/catalog/events/)**
  and **[commands](/admin-guide/catalog/commands/)**: the canonical names a driver maps a device onto, one catalog
  per lane.
- **[Follow the catalog](/admin-guide/catalog/)**: every reference in a catalog drawer is a link, and each
  drawer lists what uses the row.
- **[Standards](/admin-guide/catalog/standards/)**: the contract a system is built to, and the slots a conforming
  system fills.

Automation is what happens when a value crosses a line:

- **[Rules and severity](/admin-guide/automation/rules/)**: the event rules that raise and clear alarms, and the
  severity levels they raise at.
- **[Calc rules](/admin-guide/automation/calc-rules/)**: values derived from other values, for rules to judge.
- **[Notifications](/admin-guide/automation/notifications/)**: the targets, action rules and messages that tell
  somebody about an alarm.
