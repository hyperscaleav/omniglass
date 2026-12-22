---
title: "With no database set, Omniglass runs a real Postgres of its own"
date: 2026-12-22
status: Accepted
summary: "A release binary carries a pinned Postgres build and runs it when no DSN is set: unpacked on first use, on loopback, stopped with the server however the server ends. One Postgres major per Omniglass minor. Not SQLite, and nothing is downloaded at run time"
refs: [3946, 19, 57, 3402, 2818, 3947]
---

- **Date:** 2026-12-22 | **Status:** Accepted | **Pages:** [installation](/deployment/install/), [storage](/developer/architecture/storage/), [scaling](/developer/architecture/scaling/), [container image](/deployment/container-image/)
- **Decision:** `omniglass server` with no DSN starts a Postgres it brings with it. It is the default, not
  a flag. The build is inside the release binary, and one Postgres major is pinned for each Omniglass
  minor. A DSN turns all of it off. This was decided on #19, whose number is in the closed range, so it
  is filed under its follow-up, #3946.
- **Context:** The first thing a new person met was "install a database". For a small site, a demo or a
  class, that is where many stop.
- **Why real Postgres.** Storage is about 112,000 lines of SQL written for Postgres, and leans on JSONB,
  partitions, advisory locks, `SKIP LOCKED` and LISTEN/NOTIFY. Rejected: SQLite, which would be a second
  storage layer and a second set of tests for good; PGlite, which takes one connection at a time.
- **Why bundled.** A site with no internet must be able to start. Rejected: a download on first run, and
  building Postgres ourselves, which would make every Postgres security release ours to build for five
  platforms. The builds are the zonky ones on Maven Central, pinned by hash.
- **Why a helper process and locks.** An earlier try (PR #18) left Postgres running when the server died.
  A program that is killed cannot clean up, so something else has to: the helper is Postgres's parent and
  stops it when its pipe to the server closes. Rejected: a process number in a file, which can name an
  unrelated program after a crash, and Linux's parent-death signal, which macOS does not have.
- **Why the image has none.** The bundled Linux build needs glibc, libstdc++ and a shell. The product
  image has none of them, and gaining them would make every production install carry what it does not use.
- **What it moves.** With no DSN, the data folder's default is the user's own, not `.omniglass` in the
  current folder. Otherwise a start from another folder would find the database and not the key its
  secrets are sealed under. The built-in `localhost:5432` DSN is gone.
- **What it holds back.** Postgres cannot read another major's data, so the pin stays on 18 until backup
  and restore exist (#3946). Data from another major is refused and left alone.
