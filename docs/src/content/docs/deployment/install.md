---
title: Installation
description: "Download one file and run it: a release binary brings its own database, or uses a PostgreSQL you run. Or run the container image."
sidebar:
  order: 1
---

Omniglass ships as a single self-contained binary with the operator console compiled in, so
one file is the whole app: every run mode (`server`, `outpost run`, `migrate`, `bootstrap`, `token`)
is the same binary with a different first argument. Download it and start it, and you have a working
install. There is no database to set up: the binary brings its own. You can also run the
[container image](/deployment/container-image/), which needs a PostgreSQL database you run.

## Download a binary

Each [GitHub Release](https://github.com/hyperscaleav/omniglass/releases) carries an archive
per platform:

| OS | Architectures | Archive |
|----|---------------|---------|
| Linux | `amd64`, `arm64` | `.tar.gz` |
| macOS | `amd64` (Intel), `arm64` (Apple silicon) | `.tar.gz` |
| Windows | `amd64` | `.zip` |

Download the archive for your platform, verify it against `checksums.txt`, extract the
`omniglass` binary, and put it on your `PATH`:

```bash
VERSION=0.1.0   # the release tag, without the leading v
BASE=https://github.com/hyperscaleav/omniglass/releases/download/v$VERSION

curl -sSLO $BASE/omniglass_${VERSION}_linux_amd64.tar.gz
curl -sSLO $BASE/checksums.txt
sha256sum --check --ignore-missing checksums.txt

tar xzf omniglass_${VERSION}_linux_amd64.tar.gz
sudo install omniglass /usr/local/bin/
omniglass --version
```

Each archive also ships an SBOM (`.sbom.json`) alongside its checksum.

### macOS: first run

Gatekeeper quarantines a freshly downloaded binary. Clear the quarantine attribute once:

```bash
xattr -d com.apple.quarantine omniglass
```

## Run it

Start the server as a normal user:

```bash
omniglass server
```

The first start takes a few seconds. It unpacks PostgreSQL, makes a database, and starts serving. It
needs no internet. Leave it running, and in a second terminal make the first account:

```bash
omniglass bootstrap alice --password 'choose-a-long-one'
```

Now open `http://localhost:8080/web` and sign in. Ctrl-C stops the server and its database. The next
start finds everything as you left it. To drive the server from the command line, see
[the CLI](/developer/integration/cli/).

### The database it keeps

When no database is set, the server runs a real PostgreSQL of its own. It starts and stops with the
server, and only this machine can reach it. Everything it keeps is in one folder:

| System | Folder |
|---|---|
| Linux | `~/.local/share/omniglass` |
| macOS | `~/Library/Application Support/omniglass` |
| Windows | `%LocalAppData%\omniglass` |

The folder holds the database (`postgres/`) and the key file that locks your stored secrets.
**To back up, stop the server and copy the whole folder.** The database without the key cannot open
its secrets.

- `OMNIGLASS_DATA_DIR` moves the folder. `OMNIGLASS_EMBEDDED_DATA_DIR` moves only the database.
- The database uses port 15432. If something else has that port, set `OMNIGLASS_EMBEDDED_PORT`.
- `bootstrap`, `token` and `set-password` work beside a running server or without one.
- One server at a time can use a folder. A second one is refused.
- **To upgrade,** stop the server, replace the binary, run `omniglass migrate`, and start the server.
- PostgreSQL will not run as root, or as an administrator on Windows. The server says so and stops.
- On Linux it needs glibc 2.27 or newer and libstdc++, which every common desktop and server
  distribution has. Alpine does not.
- Its own messages are in `postgres/postgres.log`.

It suits a small site, a demo, or learning. For a fleet you depend on, run your own database.

### Use your own database

Set `OMNIGLASS_DSN` to a PostgreSQL database you run, and the binary starts none of its own. Make the
tables first with `omniglass migrate`, then start the server:

```bash
export OMNIGLASS_DSN='postgres://user:pass@host:5432/omniglass?sslmode=require'
omniglass migrate
omniglass server
```

[Container image](/deployment/container-image/#running-it) has the same steps for the image, and
[running in production](/deployment/production/) has the sizes and the backups.

### Try it with a simulated fleet

To see it with devices to watch, run `omniglass lab run`, which needs only Docker: it brings up a working
omniglass, its own Postgres and an edge outpost per site collecting from a simulated fleet, prints the console's
address and the login, and removes it all on Ctrl-C. [Your first ten minutes](/getting-started/first-ten-minutes/) walks through it.

To run a simulated fleet beside an outpost, see [running a simulator](/deployment/simulator/).

## Limits today

- **The database it keeps is proven on Linux only.** The macOS and Windows builds carry it too, but nobody has run it there yet. Tracked in [#3947](https://github.com/hyperscaleav/omniglass/issues/3947).
- **It stays on PostgreSQL 18.** There is no way yet to carry its data to a newer major version, so Omniglass will not move to one until there is. Data from another major version is refused and left untouched. Tracked in [#3946](https://github.com/hyperscaleav/omniglass/issues/3946).
- **macOS binaries are not notarized.** They are not codesigned or notarized, so clear the quarantine attribute on first run as above. Tracked in [#58](https://github.com/hyperscaleav/omniglass/issues/58).
