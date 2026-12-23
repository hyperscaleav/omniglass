---
title: Overview
description: "Installing Omniglass and running it in production: the binary, the container image, Helm, and operating it."
sidebar:
  order: 0
---

**For:** the people who install Omniglass and keep it running: the platform or IT team that owns
the server, its PostgreSQL database and the outposts that collect from the fleet. The server
collects too, from any endpoint no outpost holds, so a small install can run with no outpost.

Omniglass is a single self-contained Go binary with the operator console compiled in. It keeps its data
in PostgreSQL: a release binary brings one for a small install, and production uses a database you run. A deployment is that one binary in one of its run modes (`server`,
`outpost run`, `migrate`) and a database; how it scales is
[scaling and deployment](/developer/architecture/scaling/). To try it first with nothing but Docker, [the lab](/developer/contributing/lab/)
brings up a working omniglass with a simulated fleet; it is for learning, not production.

**In this section:** pick the path that fits where you are running it.

- **[Install](/deployment/install/)** downloads one file for your system and runs it, database included.
- **[Container image](/deployment/container-image/)** is the published distroless image, its tags,
  its configuration and the `migrate` then `server` flow.
- **[Deploying with Helm](/deployment/helm/)** is the chart that serves production (BYO Postgres) and
  disposable previews (bundled Postgres) from one set of values.
- **[Running in production](/deployment/production/)** covers sizing PostgreSQL, backups, upgrades and
  what is still to come.
- **[Running a simulator](/deployment/simulator/)** serves a simulated fleet to an outpost.
- **[PR preview environments](/developer/contributing/pr-previews/)** give a pull request a live copy of the console.

Once a server is up, managing accounts and access moves to the [Admin Guide](/admin-guide/).
