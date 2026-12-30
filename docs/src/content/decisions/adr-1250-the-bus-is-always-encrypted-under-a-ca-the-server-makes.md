---
title: "The bus is always encrypted, under a certificate authority the server makes for itself"
date: 2026-12-30
status: "Accepted"
summary: "The connection between the server and its outposts always uses TLS. The server makes its own certificate authority, the enrollment token carries its fingerprint, and the outpost trusts that authority alone. There is no plaintext mode. A certificate for each outpost comes next. Amends ADR-0036"
refs: [1250, 3267]
---

- **Date:** 2026-12-30 | **Status:** Accepted | **Pages:** [outposts](/concepts/collection/outposts/), [identity and access](/concepts/access/identity-access/), [messaging](/developer/architecture/messaging/), [production](/deployment/production/)
- **Context:** the bus carries device passwords to the outposts, and it was not encrypted. The enrollment token
  was also the outpost's bus password, and the claim sent it to an API that may be plain HTTP.
- **Decision:** encrypt the bus first, then give each outpost a certificate of its own.
  1. **The server is its own certificate authority (CA).** It makes the CA at its first start and keeps it in
     Postgres, the private key sealed under the encryption key, so every server on one database shares it. Each
     server signs its own bus certificate and renews it. Nobody handles a certificate file.
  2. **The enrollment token carries the CA's fingerprint.** The token already travels from the server to the
     outpost by a path the operator trusts, so the outpost can check the CA it is handed over plain HTTP.
  3. **Trust rests on the CA, not on an address.** The CA signs nothing but bus certificates, and they all carry
     one fixed name. So the bus can sit behind a load balancer or a tunnel that passes TLS through.
  4. **The claim sends no secret.** The outpost sends the hash of its token's secret, and the reply holds the bus's
     address and the CA. The hash alone does not sign in to the bus.
  5. **There is no plaintext mode,** labs included, and TLS starts before the first NATS message.
  6. **A server that cannot open the CA's key does not start.** Making a new CA on its own would cut off every
     outpost without a word. `omniglass reset-bus-ca` is the way out, and also how a leaked CA is replaced.
- **Next:** a certificate for each outpost (mutual TLS), with a token that works once. Until then an outpost still
  signs in with its token's secret, inside the encrypted connection.
- **Rejected:** a pre-shared key (PSK): Go's TLS library does not offer it, and the key would be one more secret to
  hand out. Certificates the operator supplies: a file to make, place and renew on every install, for a connection
  only our own two programs use. A setting that allows plaintext: someone would leave it on. Trusting whatever CA
  the first claim returns: anyone who can answer that call could read everything after it. Both steps in one
  change: the bus would have stayed open until the larger one was done.
- **Breaking:** the upgrade ends every outpost's token, since each was sent unencrypted at least once. Every outpost
  is enrolled again, and started with its new token.
