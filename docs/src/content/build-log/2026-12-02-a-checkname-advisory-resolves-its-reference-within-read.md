---
title: "A checkName advisory no longer says whether an unreadable parent exists (#3008)"
date: 2026-12-02
refs: [3008, 1964, 1343]
---

`POST /locations:checkName`, `/systems:checkName` and `/components:checkName` resolved the parent and
the location they were asked about with no scope, so a caller holding only the route's `:update`
learned whether a parent outside its read existed (200 against 404) and, by asking about child names,
which names sat under it. The reference now resolves within the caller's read scope on its tier, and an
unreadable reference gets the answer a reference to nothing gets, byte for byte; whether the name is free
is still answered across the whole bucket, readable or not, because the unique constraint is
([ADR-3008](/architecture/decisions/#adr-3008-a-checkname-advisory-resolves-its-reference-within-read)).
The advisory serves a create form; the console's rename Check, which sent the row's own placement and so
would have failed for a grant on that row alone, now asks the rename itself: `:rename` on components,
systems, locations and user groups takes `validate_only`, answering exactly as the rename would and
writing nothing.
Tests: `TestACheckNameReferenceOutsideReadIsNotDisclosed`, `TestARenameDryRunAnswersAsTheRenameAndWritesNothing`, `TestLocationCheckNameIsScopedToPlacement`
and `TestSystemCheckNameIsScopedToPlacement` (`internal/api`), and `namecheck.test.ts` and `EntityForm.test.tsx` (`web`).
