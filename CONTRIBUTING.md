# Contributing to Omniglass

Omniglass is built in the open, one vertical slice at a time. This document is the
contract for how a change gets in. Start with the
[Contributing guide](https://docs.omniglass.hyperscaleav.com/developer/contributing/) on the docs
site (the five doctrines, the design system, the workflow in short). The full process pages live
beside the skills that run them, under `.claude/skills/<skill>/references/`:
[API first](.claude/skills/contribute/references/api-first.md),
[Test-driven](.claude/skills/contribute/references/test-driven.md),
[Docs with everything](.claude/skills/contribute/references/docs-with-everything.md),
[The learning-tool restriction](.claude/skills/contribute/references/learning-tool.md),
[Primitive first](.claude/skills/contribute/references/primitive-first.md),
[The design system](.claude/skills/assess-ui/references/design-system.md),
[Slice workflow](.claude/skills/ship-slice/references/slice-workflow.md),
[Labels and the board](.claude/skills/contribute/references/labels.md) and
[Release and CI](.claude/skills/contribute/references/release-ci.md). This file is the
operational checklist.

## The cardinal rules

1. **Everything is a pull request.** No direct commits to `main`. `main` is protected by
   a ruleset: squash-merge only, no direct pushes. CI gates and required review land with
   the toolchain; today the only automated PR check is the docs-site deploy, and no
   approving review is required during solo bootstrap.
2. **Everything is an issue.** Work is tracked as GitHub issues grouped under epics.
   We do not keep TODO docs in the tree and we do not write `// TODO` without an issue
   reference (`// TODO(#123): ...`). If it is worth doing later, it is worth an issue.
   The one exception is a security finding in `main` or a release: its details never go in a public
   issue, pull request, commit or chat. See [security findings](https://docs.omniglass.hyperscaleav.com/developer/contributing/#security-findings)
   and [SECURITY.md](SECURITY.md).
3. **Test first.** A change that adds or alters behavior carries a test that failed
   before the change and passes after. A bug fix starts with a failing regression test.
4. **Docs with everything.** A user-facing change ships the docs that teach it, in the
   same PR. See the docs-touched gate below.
5. **One shippable slice per PR.** Prefer a thin vertical cut that a user can observe
   over horizontal scaffolding.

## Prerequisites

- **Docker** is all `make` and the lab need. The bare `make` builds the image `omniglass:dev` and
  exports this machine's binary to `bin/omniglass` from one Dockerfile, so neither Go nor Node is
  required to build or run omniglass. `make` builds and runs nothing else; running goes through the
  CLI (`./bin/omniglass lab run`, or `make lab`). See
  [the lab guide](docs/src/content/docs/developer/contributing/lab/index.mdx).
  Behind a proxy that checks secure connections, set `EXTRA_CA_CERT` to its certificate (a PEM file):
  see [building behind a proxy](docs/src/content/docs/developer/contributing/lab/running.mdx).
- **Go and Node** are needed for `make test` (the Go tiers and the SPA's typecheck and vitest
  suite), `make gen`, and the console's fast loop below. `make dev` builds the `make` outputs and
  runs `pnpm install` in `web/`, so the loop is ready; it starts nothing. Node is the major in
  `.nvmrc` (CI's setup-node reads it too, and `nvm use` picks it up). The console and the docs
  site both install with pnpm 10 (`npm install -g pnpm@10`), since Node no longer ships corepack;
  in `web/`, pnpm switches itself to the exact version `package.json`'s `packageManager` names.

### The console's fast loop

Run a lab in one terminal and the console from source in another:

```bash
./bin/omniglass lab run       # terminal 1: the lab, console on http://127.0.0.1:8080/web
cd web && pnpm run dev        # terminal 2: the console from source with hot reload, /api proxied to the lab
```

The Vite dev server proxies to `http://127.0.0.1:8080`; for a lab on another `--port`, set
`OMNIGLASS_LAB_URL` (`OMNIGLASS_LAB_URL=http://127.0.0.1:8081 pnpm run dev`). A change to server,
outpost or simulator Go code needs `make` again (the image rebuilds from cache), then the lab.

## Workflow

```bash
git fetch origin main
git switch -c <type>/<short-name> origin/main
# ... work, test-first ...
git push -u origin <type>/<short-name>
# open a PR; title is "<type>: <description>"
```

- **Branch prefix and PR title** use the conventional-commit type: `feat`, `fix`,
  `docs`, `ci`, `chore`, `refactor`, `test`, `perf`. CI will enforce the PR-title format
  once the toolchain lands; today it is convention.
- **Squash merge only.** The PR title becomes the commit on `main` and a line in the
  next release's notes, grouped by its type, and its type picks the next version: release-please
  cuts every release from `main` when its release PR is merged, with no release branches (see
  [Release and CI](.claude/skills/contribute/references/release-ci.md)).
- **Validate locally before pushing.** Once the Go toolchain lands, `make test-short`
  for fast iteration and `make test` before opening the PR. Do not lean on CI to find
  what a local run would.

## The per-PR gate (what CI will check)

The workflows behind these gates, and which of them are automated today, are in
[Release and CI](.claude/skills/contribute/references/release-ci.md).

| Gate | What it means |
|---|---|
| **Tests** | The full `make test` gate (the SPA typecheck and vitest suite, every Go tier, the NET_ADMIN tier) plus the browser e2e tier run on every PR and on `main`. |
| **Docs touched** | A feature PR changes `docs/` (docs-with-everything); held in review by the ship-review's Docs line, not by a workflow. |
| **Conventions** | gofmt, lint, naming, no em-dashes in written artifacts, API-drift + route coverage (once the API exists). |
| **PR title** | Conventional-commit format. |
| **Review** | Not required during solo bootstrap (the `main` ruleset enforces zero approvals); the target is at least one approving review as the project grows. The image build runs on every PR; only the preview environment (`run:preview`) is label-gated. |

## House style

- **No em dashes** in written artifacts. Use commas, colons, periods, or parentheses.
- **Head-noun-last naming** (`<qualifier>_<genus>`), matching the [glossary](https://docs.omniglass.hyperscaleav.com/reference/glossary/).

## Licensing of contributions

Omniglass is licensed under the GNU AGPL v3.0. By contributing, you agree your
contribution is licensed under the same terms. Do not paste code you do not have the
right to submit under the AGPL.
