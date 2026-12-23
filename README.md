# Omniglass

**Omniglass is an open observability and control plane for AV and IT fleets, and a
place to learn how one is built.** It is a single Go binary over a PostgreSQL
database, its own or yours: collect telemetry from devices, type it into owned properties, model health
across systems and locations, alarm on it, and act.

It is two things at once, on purpose:

- **A working tool.** Run it, point it at your fleet, and operate.
- **A learning tool.** The same binary serves an interactive docs and concept site at
  `/docs`. Concepts and data flows are taught *in the product*, against real or
  simulated data, not just described in a wiki.

> [!CAUTION]
> **Pre-production software. Do not use it in production yet.** Omniglass has not
> reached 1.0. Until it does, breaking changes can land in any release, at any time,
> without notice.
>
> It is built in the open, one vertical slice at a time. The docs at
> [docs.omniglass.hyperscaleav.com](https://docs.omniglass.hyperscaleav.com) describe what is
> built today, and the plans live in the GitHub epics.

## Design principles

- **Single binary, run modes.** One artifact runs as `server`, `outpost`, or `migrate`.
- **Postgres, and only Postgres.** Bring a standard managed PostgreSQL, or let the binary run
  its own. No bespoke datastore.
- **API first.** The Go API is the contract; the web app and CLI are generated clients.
- **Test first.** A behavior change ships with the test that failed before it.
- **Docs with everything.** A feature is not done until the docs that teach it ship
  with it.
- **Functional and pedagogical.** Every operator surface should also teach the concept
  it operates on.
- **Primitive first.** Build the reusable primitive, then consume it; do not inline a
  one-off where a primitive belongs.

## Quick start

With Docker running (Linux, macOS or Windows), three commands bring up a working omniglass to learn
on: the server and console, its own Postgres, and an edge outpost collecting from a simulated fleet.

```bash
git clone https://github.com/hyperscaleav/omniglass.git && cd omniglass
make                      # builds bin/omniglass and the omniglass:dev image, with only Docker
./bin/omniglass lab run   # the lab: prints the console's address and the login; Ctrl-C stops it
```

`make lab` is the short form of the last two. With a
[release binary](https://github.com/hyperscaleav/omniglass/releases), run `omniglass lab run`.
The console is at `http://127.0.0.1:8080/web`, signed in as `dev` / `dev`.
[Your first ten minutes](https://docs.omniglass.hyperscaleav.com/getting-started/first-ten-minutes/) is the guide:
bring the lab up, then break a device in the console in ten steps. What a lab runs, and why Docker is
required, is on [the lab page](https://docs.omniglass.hyperscaleav.com/developer/contributing/lab/).

## Repository layout

Today the repo is the docs site plus project meta:

```
docs/             the Astro Starlight docs + learning site (published; later embedded)
go.mod            the Go module
```

The code lands one vertical slice at a time, into this target shape:

```
cmd/omniglass     entrypoint (server | outpost | migrate)
internal/         the application (storage gateway, collection, rules, api, ...)
db/migrations/    dbmate schema migrations (pure DDL)
web/              the operator SPA
```

## Documentation

The architecture, concepts, and contributor guide live in [`docs/`](docs/) and are
published at [docs.omniglass.hyperscaleav.com](https://docs.omniglass.hyperscaleav.com).
Start with [Getting Started](https://docs.omniglass.hyperscaleav.com/getting-started/).

## Contributing

All work happens through pull requests against `main`, tracked as GitHub issues under
epics. Read [CONTRIBUTING.md](CONTRIBUTING.md) before opening a PR. The short version:
test-first, ship the docs, conventional-commit PR title, squash-merge. `main` is
protected by a ruleset (squash-only, no direct pushes); the automated CI gates land
with the toolchain.

## License

Omniglass is licensed under the **GNU Affero General Public License v3.0**. See
[LICENSE](LICENSE). If you run a modified Omniglass as a network service, the AGPL
requires you to offer your users the corresponding source.
