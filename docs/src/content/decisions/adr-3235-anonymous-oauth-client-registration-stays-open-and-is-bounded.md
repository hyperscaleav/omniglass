---
title: "Anonymous OAuth client registration stays open and is bounded"
date: 2026-12-05
status: Accepted
summary: "Dynamic client registration stays open to anonymous callers, because MCP clients register before anyone signs in. It, and the authorize read that stores a metadata-document client, are rate limited per client address and in total (in memory, 429 with Retry-After), and the clients nobody consented to expire after a day and are capped at 1000 in Postgres, the oldest removed first. A consented client is never removed by either bound."
refs: [3235, 2048, 2074, 3226]
---

- **Date:** 2026-12-05 | **Status:** Accepted | **Pages:** [identity and access](/concepts/access/identity-access/#mcp-clients-sign-in-with-oauth-21), [connect an agent](/developer/integration/agents/#sign-in-from-the-client)
- **Decision:** (#3235, extending [ADR-2048](/developer/architecture/decisions/adr-2048/).)
  1. **Registration stays anonymous.** `POST /oauth/register` takes no session. An MCP client
     registers (RFC 7591) as the first step of its sign-in, before its person has opened the
     console, so requiring a signed-in caller would break every client that registers rather than
     publishing a metadata document.
  2. **It is rate limited, and so is every anonymous path that stores a client.** Each client
     address (as the trusted proxies resolve it; an IPv6 caller by its /64, so rotating through
     one prefix is one caller) registers ten clients at once and then one a minute; every address
     together, sixty at once and then one a second, per server. Past either, a 429 with
     `Retry-After`, before the body is read. Authorize stores a metadata-document client on its first read,
     so that read is charged to the same buckets first; re-reading a stored client adds none and is
     not charged. The buckets are the
     `ingress.Admission` primitive guest sign-in also uses
     ([#3226](https://github.com/hyperscaleav/omniglass/issues/3226)): a rate, not a record, so they
     live in the server's memory, a restart resets them and each server bounds its own share.
  3. **What is stored is bounded in Postgres.** A client nobody has consented to (`consented_at`
     unset, no token, no live code) expires a day after it registered or its metadata document was
     last read, and at most 1000 are kept, the oldest removed as each new one is stored (never the
     one just stored). Both run on registration and on a metadata-document read, under one
     transaction lock, so racing writers cannot pass the cap. A person's approval sets
     `consented_at` under the same lock; a consented client is never removed by either bound, and
     approving one already removed is a 404, not a failure.
- **Context:** the security review of guest sign-in (#3226) found that anyone who could reach a
  server could add OAuth client rows without bound. A guest cannot consent, so no access was gained,
  but the table grew without bound. Rejected: requiring a session (breaks MCP onboarding as above);
  turning registration off on a public lab (the cap and expiry already bound the table there, and
  the lab's own people would lose registration-based clients); counting a client as consented only
  while it holds a token (a client whose token was revoked or expired would then be removed, and the
  client id its software stored would stop working).
