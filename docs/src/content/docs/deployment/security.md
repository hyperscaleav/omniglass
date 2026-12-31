---
title: Security
description: "How to report a vulnerability in private, what the project scans, and what blocks a merge."
sidebar:
  order: 6
---

An Omniglass server holds the credentials for your devices and can send commands to them, so a
hole in it matters. This page says how to report one, and what the project does to catch them.

## Report a vulnerability

Report it in private with GitHub's
[report form](https://github.com/hyperscaleav/omniglass/security/advisories/new). Never put it in a
public issue, pull request or chat. The
[security policy](https://github.com/hyperscaleav/omniglass/blob/main/SECURITY.md) says which
versions get fixes, what is in scope and how soon you hear back.

Found it while working on Omniglass itself? Follow the
[rule for security findings](/developer/contributing/#security-findings).

## What the project scans

| Check | What it does | When |
|---|---|---|
| CodeQL | Reads the Go, JavaScript and TypeScript code for unsafe patterns | On pull requests and on `main` |
| Secret scanning | Looks through the repository for known kinds of keys and tokens | All the time |
| Push protection | Stops a push that holds a known kind of secret, unless the person pushing gives a reason to let it through | On each push |
| Dependabot | Warns the maintainers of a Go or npm dependency with a known vulnerability | When an advisory or a dependency changes |
| Dependabot security updates | Opens a pull request that moves to a fixed version | When the warning has a fix |

Dependabot also opens weekly pull requests that keep dependencies and build actions current. Each
release archive comes with an SBOM, a list of what is inside it, so you can check it with your own
scanner.

## What blocks a merge

A vulnerability scan may block a merge only for a **fixable** finding: one where a released version
of the affected package fixes it. A finding with no fix yet does not block, since there is nothing
to move to.

No vulnerability scan is a required check today, so none of the checks above stops a merge. Push
protection acts earlier, on the push itself.

## Limits today

- A pull request's Go and npm dependencies are not checked for vulnerabilities before it merges ([#2655](https://github.com/hyperscaleav/omniglass/issues/2655)).
- The container image is not scanned ([#2656](https://github.com/hyperscaleav/omniglass/issues/2656)).
- No scheduled scan of the published images runs ([#2658](https://github.com/hyperscaleav/omniglass/issues/2658)).
- The build workflows, Dockerfiles and Helm chart are not checked for unsafe settings ([#2659](https://github.com/hyperscaleav/omniglass/issues/2659)).
- A CodeQL finding does not block a merge ([#2185](https://github.com/hyperscaleav/omniglass/issues/2185)).
