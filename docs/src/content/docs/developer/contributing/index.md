---
title: Overview
description: "How Omniglass is built: the five doctrines, the design system, the PR-only workflow, and where the full process pages live."
sidebar:
  order: 200
---

Omniglass is public from its first commit and built one vertical slice per pull request. Work
starts as an approved GitHub issue, is built test-first in a worktree on its own branch, ships its
docs in the same PR, and merges through the queue. A change you want to make starts at the issue, not
the code.

The full process pages are not on this site. They live in the repository beside the skills that run
them, under `.claude/skills/<skill>/references/`, so they read on GitHub and an agent loads them with
the skill. Each section below links its full text. The repository's
[CONTRIBUTING.md](https://github.com/hyperscaleav/omniglass/blob/main/CONTRIBUTING.md) is the
operational checklist.

## The five doctrines

**API first.** The Go API (Huma structs) is the source of truth. The OpenAPI 3.1 document, the typed
console client, the cobra CLI and the YAML JSONSchema are generated from it by `make gen`; routes are
AIP-style with `:verb` custom methods, and the read side is the views BFF. Full text:
[API first](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/api-first.md).

**Test first.** A behavior change carries a test that failed before it and passes after; a bug fix
starts with a failing regression test. Unit tests are pure and fast, integration tests run against a
real Postgres in a container, and end-to-end tests drive the API, the CLI or the console as a user
would. Full text:
[Test-driven](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/test-driven.md).

**Docs with everything.** A feature is not done until the docs that teach it ship in the same PR, and
the pages describe only what is built. Anything a generator can emit is generated rather than
hand-written. Full text:
[Docs with everything](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/docs-with-everything.md).

**Functional and pedagogical.** Omniglass is a tool and a learning tool. An operator surface also
teaches the concept it operates on, interactively, against real or simulated data, and it renders the
real engine, not a static diagram. Full text:
[The learning-tool restriction](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/learning-tool.md).

**Primitive first.** Build the reusable primitive (the expression engine, the `ViewResult` contract,
the Storage Gateway, the cascade, the timer), then consume it. Do not inline a one-off where a
primitive belongs. Full text:
[Primitive first](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/primitive-first.md).

## The design system

The console is SolidJS and daisyUI 5 on Tailwind, with Kobalte behind in-house wrappers for the
interactive primitives (dialogs, popovers, selects, tabs, toasts). It is a generated typed client over
the `ViewResult` renderer contract, and every operator-facing change ships live screenshots. Full
text:
[UI and the design system](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/assess-ui/references/design-system.md).

## The workflow

- Work is PR-only: branch from `origin/main` in a git worktree, push, open a PR titled
  `<type>: <description>` (`feat`, `fix`, `docs`, `ci`, `chore`, `refactor`, `test`, `perf`).
- No branch exists before its issue does and its scope is approved.
- `make test-short` iterates and `make test` is the gate; `make preflight` runs what the PR's required
  checks run.
- A PR that claims a performance change attaches the report from `make perf-ab BASE=origin/main PERF_HEAD=HEAD`
  (see [Comparing two builds](/developer/architecture/scaling/#comparing-two-builds)).
- PRs squash-merge through the merge queue; release-please cuts releases from `main`.

Full text:
[Slice workflow](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/ship-slice/references/slice-workflow.md),
[feature loops](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/run-feature-loop/references/feature-loops.md),
[labels and the board](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/labels.md),
[release and CI](https://github.com/hyperscaleav/omniglass/blob/main/.claude/skills/contribute/references/release-ci.md).

## Your environment

- [The lab](/developer/contributing/lab/): a working Omniglass with a simulated fleet, on Docker.
- [PR previews](/developer/contributing/pr-previews/): a live copy of a pull request, opened by a label.
