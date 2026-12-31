---
title: Files
description: "The Files directory under Values: upload, find, download, and delete the opaque bytes kept with a fleet, deduplicated and content-addressed, with a sensitive tier for confidential ones."
sidebar:
  order: 203
---

**Files** (under Values) is where you keep the **opaque bytes** that go with a fleet, a firmware
image, a device config dump, a runbook, a screenshot, a packet capture, each as a searchable **file**
handle over a deduplicated, content-addressed store ([files and blobs](/concepts/values/files/)). It sits
beside Secrets and Variables as operator-provided content, but unlike them it is not a cascaded value:
it is flat and tenant-wide, not owned at a scope.

::screenshot{#files}

It uses the same filter, column, and list controls as the fleet directories, so browsing feels the
same. Two things differ:

- The list is **flat**, not a tree, and tenant-wide rather than scoped to a subtree, so there is no
  parent.
- You **upload** rather than fill a form. **New file** opens a drawer with a file picker; the name and
  content type default from the file you choose. Choose another and the name follows it, unless you typed
  your own. Each file's detail offers **Download** and **Delete**.

## Dedup and the content hash

A file's bytes are stored once, keyed by their **content hash** (the `sha256` shown on the detail).
Upload the same bytes twice, as two handles, and they share one stored copy; the second upload adds no
storage. Deleting a file frees its bytes when no other handle still references them, so removing files
reclaims space rather than leaking it.

## Sensitive files

A file can be marked **Sensitive** (shown by a badge in the list). Use it for a competitive quote, or a
config with internal detail. A sensitive file is open only to an **admin of the whole platform**: a person
whose Admin or Owner role covers everything. Everyone else does not see it in the list, and cannot open,
download or delete it, the admin of one location included. Only those same people can mark a file sensitive
when they upload it.

Ordinary files are shared with anyone who can read files.

## Who can do what

Reading and downloading ordinary files rides the viewer floor (`file:read`). Uploading is `file:create`
and deleting is `file:delete`, the writes an operator holds. The sensitive tier (`file:read:admin` and
friends), which admin and owner carry, gates the confidential ones, and counts only from a grant over
everything.

From the CLI the same surface is `omniglass file list` / `create` / `get` / `download` / `delete`,
each taking the file by its filename where exactly one file you can see carries it
(`omniglass file download codec-firmware-2.1.4.txt`), and by the uuid a listing prints where two
share it. A filename may be almost anything but a path, a uuid, `.` or `..`: each of those would read
back as some other reference, so an upload naming one is refused.
