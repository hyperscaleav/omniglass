---
title: "The platform's catalog namespace is builtin (#1434)"
date: 2026-12-03
refs: [1434, 318]
---

The platform's catalog namespace is `builtin` (an amendment to
[ADR-0318](/architecture/decisions/#adr-0318-every-catalog-key-is-a-namespace-and-a-key)), folded into
the rollup that moves every catalog route to `{namespace}/{key}` so the URL scheme ships once:
`builtin/icmp-rtt-avg` beside `local/icmp-rtt-avg`. A forward migration moves every shipped row from
the retired name to `builtin` in place, keeping its uuid, so samples, rule inputs, contract lines and
the audit trail keep their meaning; the check that only the seed writes the platform's namespace, the
search path functions and the local-name guard move with it, and an install whose operator already
used `builtin` as a namespace is refused by name. The boot seed, the API, the CLI, the console, the
docs and the demos say `builtin`. A push still naming the retired namespace is refused, never mapped,
with a reason naming `builtin/<key>`; the word is retired in the glossary, so the docs lint catches it.
