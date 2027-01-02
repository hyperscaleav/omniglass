---
title: Production
description: "What a production Omniglass needs: BYO PostgreSQL sized for telemetry, the three chart values, upgrades and rollback, the encryption key, single sign-on through your identity provider, and its current limits."
sidebar:
  order: 4
---

A production deployment is the same binary and [chart](/deployment/helm/) as a preview, with three
values changed: a database you own, no auto-created owner, and a key you keep. The server runs as one
replica, the supported shape; [scaling and deployment](/developer/architecture/scaling/) holds the deferred
fork for more. Once it is up, mint the first owner with `omniglass bootstrap`
([the CLI guide](/developer/integration/cli/#authentication)), then move to the [Admin Guide](/admin-guide/).

## The three values

```yaml
postgres:
  enabled: false
externalDsn: "postgres://user:pass@managed-db.example.com:5432/omniglass?sslmode=require"
bootstrap:
  enabled: false
```

The bundled Postgres is an `emptyDir` and does not survive a pod restart, so it is for previews only.
`externalDsn` carries credentials: the chart makes a Secret from it and injects `OMNIGLASS_DSN` into the
server and the `migrate` init container. Supply it with `--set-file externalDsn=<file>` or fill it from
your secret tooling before install.

## What to back up

Two things hold the state, and a restore needs both:

- **The PostgreSQL database.** Take your database's own backups; the chart never touches an external one.
- **The encryption key.** Every stored secret is sealed under it, and losing it makes them unreadable
  with no recovery. Read it out after the first install and keep it outside the cluster
  ([the encryption key](/deployment/helm/#the-encryption-key)).

The server's data volume holds the embedded bus's store, which a current release keeps nothing in: a
batch is acknowledged only after its commit, and the outpost holds it until then
([durable state](/deployment/helm/#the-data-volume)). It is not the system of record.

## Running more than one server

The servers' embedded bus members can join as one core NATS cluster, so outposts reconnect through
another member when one is lost ([a clustered bus](/developer/architecture/messaging/#a-clustered-bus)).
Core NATS needs no quorum, so two servers suffice. Give each server a unique `OMNIGLASS_SERVER_NAME`,
point `OMNIGLASS_BUS_CLUSTER_ADDR` and `OMNIGLASS_BUS_ROUTES` at each other, and share one
`OMNIGLASS_BUS_CLUSTER_SECRET`. Give every server on one database the same
[encryption key](/deployment/helm/#the-encryption-key): one with another key cannot open the bus's certificate
authority, and does not start. Fix that server's key. Do not [replace the CA](#replacing-the-bus-ca), which would
disconnect every outpost. Keep the route network private: routes carry the secret but are not
encrypted yet (#3293). If another process already holds a server's bus port or cluster address, that server stops at
once and its error names the address and says it is in use. The Helm chart does not do this yet (#3274), and several servers are not
supported until the [high-availability epic](https://github.com/hyperscaleav/omniglass/issues/3218) lands.

## Upgrades and rollback

Every rollout is gated on the schema. The `migrate` init container applies pending migrations under a
Postgres advisory lock, so replicas take turns, and it refuses a database a newer release migrated, so a
pod fails there rather than serve on a schema it does not know ([how it boots](/deployment/helm/#how-it-boots)).

Only `migrate` changes the schema. The server refuses a database that is behind, so an upgrade outside the
chart is: stop the server, run `migrate` with the new release, start it.

**A bad value in the settings file now stops the server.** An earlier release started anyway. Before
you upgrade, look over the file that `OMNIGLASS_SETTINGS_FILE` names. If the new server does not
start, its log lists every problem with the setting's name: fix or remove each line
([settings](/admin-guide/values/settings/)).

**A system inside another now keeps its own settings.** The upgrade writes on each inner system the
location, tags, variables and service hours it took from a system above it, and logs each in the audit
log. A value of its own is not overwritten. Some inner systems start getting a tag or variable from the
location they are now given; the audit log names those too. A label Omniglass generated can change at a
later write, since an inner system now has a location of its own beside the outer one. After the upgrade nothing passes from an
outer system to an inner one ([ADR-4569](/developer/architecture/decisions/adr-4569/)).

**A system no longer has a parent.** The upgrade turns each parent into a membership, then drops the
`parent` fields and flags from the API and CLI. Use `member_of` to make a system inside another. A role on
an outer system no longer opens the systems inside it, or sends their alarms: give a role on the inner
system or on its location. Search the audit log for `lost_reach` to see who that affects. An inner
system with the same name as another system at its location gets the outer name in front, and the audit
log lists each one. The upgrade rewrites no label: after it, run `omniglass system previewLabels` to see which generated
labels are now out of date, and `omniglass system recomputeLabels` to write them. An address such as
`outer.$sys.name` stops working, while ids and links stay
([ADR-4588](/developer/architecture/decisions/adr-4588/)).

**A role on a location or a system now reaches more.** A role on a location does what it says to
everything there: the systems, the components and all they own, secrets included. A role on one system now
reaches the components in it. Before you upgrade, look over who holds a role on a location or a system, and
take back or narrow any that should not reach that far. Two things reach less than before. Deleting or moving a
component that is in more than one system needs that right on every one of them. And a system or a component
inside another, with a location of its own, goes by that location alone
([what a grant reaches](/concepts/access/identity-access/#scopes-and-scope-operators)).

Upgrade the server first, then every outpost, in the same window. An outpost on a version that does not
work with the server's (a different major or minor version) is paused, and shows **upgrade required**, until you upgrade it: it keeps
collecting and holds its data, and the server accepts none of it
([versions](/concepts/collection/outposts/#versions)). It holds that data on disk, in its spool folder, so
the upgrade's restart keeps it, and it sends it once it is upgraded.

**This upgrade disconnects every outpost until you enroll it again.** The connection to the server is now
[encrypted](/concepts/collection/outposts/#an-encrypted-connection), and the upgrade ends every outpost's old token.
For each one, upgrade it, enroll it again and start it with its new token. Until then it reads **down**, not
**upgrade required**. An old outpost left running still collects into its spool folder. An upgraded one started with
its old token stops and collects nothing. Finish well inside the spool's 12 hours, or the oldest data is dropped.

Size the spool folder for the longest outage you want to ride out: it keeps up to 256 MiB or 12 hours by
default (`--spool-max-mib`, `--spool-max-age`), whichever comes first, and drops the oldest past either.
In a container, mount a volume at `/var/lib/omniglass` (or point both `--spool-dir` and `--identity-dir` at
the volume) so the spool and the outpost's [identity folder](/concepts/collection/outposts/#a-certificate-for-each-outpost)
outlive the container; one outpost per folder
([the spool](/concepts/collection/outposts/#delivery-a-batch-lands-once)). An outpost from 0.1.0 is older than this check: it
cannot deliver to any later server and never shows a version
([#3319](https://github.com/hyperscaleav/omniglass/issues/3319)). Upgrade it in the same window as the server.

Migrations only move forward. Back up the database before an upgrade; a `helm rollback` to an image older
than the schema stops at `migrate`, so roll back the image only together with that backup, or roll forward.

An install upgraded from a release that stored telemetry in the bus's own store lands what the store still
holds at its first boot and then deletes it. Drain on a single member first, then cluster: a member
started clustered refuses to boot over a store that still holds those batches (it names the
`OG_TELEMETRY` stream and this step), because a clustered member runs no JetStream to land them. Boot the
upgraded member once as a single member, with no cluster port, and wait for the log line that says the
stream is drained and deleted; then start it clustered. A fresh install, or one whose store holds nothing,
has no step to take.

**After upgrading from 0.2.0, a page for your own system rule can stop.** A system's alarm now counts as
[caused](/concepts/health-and-alarms/alarms-actions/#a-parents-outage-explains-its-dependents-alarms) by the alarm
of a component it is about. That takes a High or Disaster alarm on the component, or an Average one too where the
rule reads the whole system. A caused alarm's notification is written and held back from webhooks, mailboxes and
anyone who can open that component. So if an action rule sends them only the system's alarm, for example with a
`when` that tests `system`, and no rule sends the component's, they are not told. Make an action rule send the component's alarm to the same people. That alarm's `system` is empty, so match it
another way, such as by `component`. If the component recovers and the system's rule still fires, the system's alarm
is sent then.

**A Warning no longer changes health.** In 0.2.0 an open Warning made its component read **degraded**. It now reads
**healthy**, unless a worse alarm is open, and its systems and locations follow. The alarm still opens, shows and
notifies. Where a condition should still count against health, raise its severity to Average: edit your own rule, or
override a shipped one on a [binding](/admin-guide/automation/rules/#bind-a-rule). The Warning level itself ships
with the product and cannot be edited.

**A system with an empty slot no longer reads incomplete.** `incomplete` is gone as a health value. Such a system
reads **healthy**, or what its alarms say, and the `system-incomplete` rule opens a Warning on it. An action rule
that covers Warnings, one with an empty `when` included, sends a message for every half-built system you have.
Before you upgrade, narrow those rules, for example with `rule != "system-incomplete"`, or with
`severity_rank >= 30` to leave out every Warning. A script that looks for the `incomplete` health finds none.

**After upgrading from 0.2.0, look over what each platform is linked to.** In 0.2.0 a person could tie a service's
record to the component or system it was about, with edit rights on both. The upgrade turns
each of those into a [link](/concepts/fleet/relationships/#manages-a-component-manages-a-system-or-another-component).
It keeps working, so no data stops. A link to a component now also carries commands: anyone who may command the
component can send one through the platform. Making such a link today takes
[command rights on both ends](/concepts/access/identity-access/#who-decides-a-link), and these were never
asked for that. So open each platform's own page, read its **Relationships** tab, and end any link you do not want.

**A service in a slot now degrades its system.** A service, such as a meeting platform, that you put in a system's slot before this
upgrade keeps its place and stays a member of that system. When it goes down, the system reads **degraded**, where it read
**outage** before. To keep the outage, raise the `service-outage` rule to High on the standard or on the system
([the rules that ship](/admin-guide/catalog/standards/#the-rules-that-ship)).

**Values a platform reported before the upgrade may not name their record.** From this release a value names the
[record it came from](/concepts/fleet/relationships/#who-reported-a-value-and-what-it-is-about), so purging a wrong
link takes its values back. The upgrade moves no stored value and changes none. It names the record of a metric
where the platform only ever had one link to that component or system. The audit log says whether there was
another one, such as an ID you deleted or moved to another component. Where there was, or where the audit log does
not go back far enough to say, the older metrics name no record. Older properties, events and log lines do not
name theirs either. Purging a wrong link leaves all of those on the component.

**Some links may say they have never reported, until they next do.** Where a platform had more than one link to a
component or system, the upgrade cannot tell which one its last value came from, so none of them claims it. A
[command](/concepts/telemetry/commands/#sent-through-another-component) through such a link is refused until the platform reports it again.

**Some older values stop being the current one, until the platform next reports.** A value that names no record is
the current one only through a link that was already there when the value was reported. So where an ID was replaced by
another one on 0.2.0 that has not reported yet, the component shows no current value, and an alarm on the old value
closes. The old value stays in the history. The next report sets the current value, and opens the alarm again if it
should.

**If you already run 0.3.0,** it named a record on some metrics that an earlier link had sent. Do not purge a
link before you upgrade: the purge would take those older metrics off the component. This upgrade
takes the wrong names off, and moves nothing. What a platform sent since you took 0.3.0 is stored together with the older
metrics there, so purging that link later leaves both on the component. Metrics that a purge on 0.3.0 already took
do not come back to the component. They are still stored, under the record.

**This upgrade reads your largest tables.** It checks and indexes the property, event and log line tables, one
after the other. Reads go on meanwhile, and nothing can be written to a table while its indexes are built. On a
test machine it took 13 seconds in all, and at most 4 for one table, with 5 million properties, 5 million events
and 10 million log lines. Time grows with the size of the tables. The server is stopped while it migrates, and
your outposts keep what they collect until it is back.

**This upgrade copies your health history.** Health changes now have a table of their own, where they are
[kept for good](/concepts/health-and-alarms/health/#health-is-recorded-as-a-transition), and the upgrade copies the
ones you have into it. On a small test machine, copying 2 million changes from a table of 5.4 million properties
took 9 seconds. The server is stopped meanwhile. The new table took 316 MB of disk, and the copy wrote 450 MB of
write-ahead log.

**Deleting a platform takes more rights than it did.** It now takes history from the components and systems the
platform reported on, so it needs the right to edit each of them. Someone who holds less is refused, and told how
many are outside their access
([what a delete takes](/concepts/fleet/relationships/#deleting-a-service-deletes-what-it-reported)).

## Sizing PostgreSQL

Postgres ships with settings sized for a small machine it shares with other work, and a fleet's
telemetry is a steady stream of writes. Set these in `postgresql.conf` (or as `-c` flags on the
`postgres` command). The scale lab runs the same settings, its `shared_buffers` also held to what
its simulated fleet leaves of the host, so a figure it measures is one a sized production database
would see:

| setting | value | why |
|---|---|---|
| `shared_buffers` | a quarter of the host's memory, up to 8 GB | the stock 128 MB holds a fraction of the recent telemetry, so reads that should hit memory go to disk |
| `max_wal_size` | `8GB` | the stock 1 GB had a 3,000-system soak checkpointing on WAL volume four times as often as on its timer, with commits stalling behind each checkpoint; leave 8 GB of disk free for it beside the data |
| `checkpoint_timeout` | `15min` | with the larger WAL, spaces checkpoints out to one each 15 minutes |
| `wal_compression` | `lz4` | compresses the full-page images each checkpoint forces into the WAL, for a little CPU |
| `track_io_timing`, `track_wal_io_timing` | `on` | records time spent in reads and WAL writes, so `pg_stat_io` says when the disk is the bottleneck |

Leave `synchronous_commit` on. Turning it off trades durability for throughput: a crash loses the
last transactions the server already acknowledged, and an acknowledged sample that disappears is the
loss the platform exists to measure. `track_commit_timestamp=on` is needed only by
[`omniglass lab measure`](/developer/contributing/lab/measuring/#measuring-a-scale-lab), which reads ingest lag from commit
times.

In a container, `shared_buffers` is not held in `/dev/shm`: Postgres maps it as anonymous memory, so
count the buffers against the container's memory limit. `/dev/shm` holds the segments parallel
queries share, and Docker's default 64 MB can be too small for a large parallel hash join, which then
fails with `could not resize shared memory segment`; raise it with `docker run --shm-size` or
Compose's `shm_size`.

## Hardening and TLS

When the server runs behind a reverse proxy, name the proxy ranges in `OMNIGLASS_TRUSTED_PROXIES` (for
example through `server.extraEnv`) so forwarded client addresses are honored. The default trusts loopback and private ranges.

The connection between the server and its outposts is always encrypted, with nothing to set up
([an encrypted connection](/concepts/collection/outposts/#an-encrypted-connection)). If outposts reach the bus
port through a load balancer or a tunnel, have it pass TLS through instead of ending it.

Each outpost keeps its key and certificate in its identity folder, `identity/<name>` under the data folder. In a
container, give the outpost a volume at `/var/lib/omniglass`, which holds its spool folder too. Without one, a new
container has no certificate, and the outpost has to be enrolled again:

```sh
docker run -d --name omniglass-outpost -v omniglass-outpost:/var/lib/omniglass \
  -e OMNIGLASS_SERVER -e OMNIGLASS_OUTPOST_NAME -e OMNIGLASS_OUTPOST_TOKEN \
  ghcr.io/hyperscaleav/omniglass outpost run
```

### Replacing the bus CA

The bus has its own certificate authority (CA), sealed under the encryption key. A server that cannot open it
does not start, and its error says so. First check that the server has the encryption key it had before.
Replace the CA only when that key is lost, or when someone may have the CA's private key:

```sh
omniglass reset-bus-ca --yes
```

Run it where the server runs, so it finds the encryption key the server will start with. It ends every
outpost's token and certificate.

Then restart every server, enroll every outpost again, and start each one with its new token. Until then
no outpost connects.

## Single sign-on

People can sign in through your organization's identity provider over OpenID Connect (the
authorization code flow with PKCE). One provider is connected per install. Sign-in starts at
Omniglass, never at the provider, and an identity signs in only once it is linked to a person
([linking](/admin-guide/access/users/)); nothing links by email. Owners keep password sign-in as the way in when
the provider is down.

**1. Register Omniglass at the provider** as a confidential web application:

- Redirect (callback) URI: the console's address plus `/auth/oidc/callback`, for example
  `https://omniglass.example.com/auth/oidc/callback`. Omniglass builds it from the address the request
  reached it at, believing a forwarded `https` only from a peer in `OMNIGLASS_TRUSTED_PROXIES`, so set
  that behind a TLS-terminating proxy or the callback reads `http://` and the provider refuses it.
- Scopes: `openid email profile offline_access`. `offline_access` is what makes the provider issue a
  refresh token, which the re-check below needs; some providers grant it from a setting rather than a
  scope (Okta: allow the refresh token grant; Google: it is `access_type=offline`, which Google gives a
  confidential client on first consent).
- Note the client id and client secret it gives you.

**2. Store the client** as a platform secret of type `oauth2-client`, its `client_id` field the
client id and its `client_secret` field the secret, from **Admin > Secrets** or the CLI, or declare it
from the server's environment ([environment secrets](/deployment/container-image/#configuration)).
The two rotate together because they are one secret.

**3. Point the `sso` settings at it.** From **Admin > Settings**, the CLI, the settings file or the
environment (`OMNIGLASS_SETTING__SSO__ISSUER`, `OMNIGLASS_SETTING__SSO__CLIENT_SECRET`):

```sh
omniglass setting update sso --body '{"issuer": "https://login.example.com/realms/corp", "client_secret": "corp-sso"}'
```

or, with nothing to create in the console, entirely from the server's environment: the two settings
below, and the client as an env-backed platform secret named `corp-sso` (an `OMNIGLASS_SECRET__` variable
holding `{"type":"oauth2-client","fields":{"client_id":"...","client_secret":"..."}}`).

```bash
OMNIGLASS_SETTING__SSO__ISSUER=https://login.example.com/realms/corp
OMNIGLASS_SETTING__SSO__CLIENT_SECRET=corp-sso
```

- `issuer` is the provider's issuer exactly as its tokens carry it (its discovery document is
  `<issuer>/.well-known/openid-configuration`). Empty turns single sign-on off.
- `client_secret` names the `oauth2-client` secret. Naming it, or moving `issuer` while one is bound,
  from the console or API takes `secret:bind` on that secret, since every sign-in sends it to the
  issuer's token endpoint; the settings file and environment are trusted as deployment config.
- `scopes` (default `openid email profile offline_access`), `groups_claim` (default `groups`, the claim
  [identity provider groups](/admin-guide/access/roles/#identity-provider-groups) are read from), `recheck_minutes` (default 15) and `recheck_grace_minutes` (default
  60) are explained below.

**4. Let the server reach the provider.** Discovery, the key set and the token exchange go through
the server's outbound client: TLS verified, no redirect followed, no proxy from the environment, every
call bounded. A cloud provider on the public internet needs nothing more. A provider on your own
network (an on-premises Keycloak or ADFS) is reached only when the notification settings' `egress_allow` names its
host or range, exactly as an internal webhook is, and plain `http` is admitted only to a host named
there.

**5. Link people.** An administrator links each person to their identity from the person page, or the
person links their own from their profile with their password (the only path for an owner). The
sign-in page then shows **Sign in with SSO**.

### When someone leaves

Omniglass learns of a removal only by asking, and there is no SCIM push yet. Every `recheck_minutes`
(15) the server redeems each link's refresh token at the provider. When the provider refuses it
(`invalid_grant`), every session and API token the person made through single sign-on is revoked in
one audited step, and the person can sign in again only if the provider lets them. So a removed person
keeps access for **up to 15 minutes after the provider starts refusing**, and longer if the provider
is slow to. **Disabling the person in Omniglass is the instant cut-off.**

If the provider cannot be reached or answers with an error, nothing is revoked: the server retries
at the next pass, and once a link has gone `recheck_grace_minutes` (60) without an accepted refresh its
sessions and tokens are refused until one is, so an outage suspends SSO access for a while and
destroys nothing (owners still have their passwords). A provider that issues no refresh token gets no
long-lived access: a session through it lasts `recheck_grace_minutes`, and minting an API token from
it is refused. A provider that issues the refresh token only on first consent (Google does) keeps
working: a later sign-in that brings none keeps the one the link already holds. An API token
an owner minted from a password session is not an SSO credential and is not re-checked.

Each link is claimed in the database before its refresh token is redeemed, and the token redeemed is
the one that claim read. Two servers sweeping at once therefore never redeem one token twice, which a
provider that rotates refresh tokens would refuse as a reuse and the re-check would then treat as a
removal. A sign-in that brings a new refresh token while a link is claimed ends the claim: the sign-in's
token stands, and the re-check neither keeps what it redeemed nor revokes anything for that link. A
claim is released once the provider answers; one held by a server that stopped mid-pass lapses after
five minutes, and that link is re-checked at the next pass.

How soon a refusal comes depends on the provider (as each one's documentation stood in November
2026):

| Provider | When it refuses the refresh | Runbook when someone leaves |
| --- | --- | --- |
| Entra ID | Once an admin revokes the person's sessions; disabling the account alone is not documented to revoke refresh tokens. A group change can take up to a day to reach issued tokens, and a B2B guest's tokens are not revoked in the resource tenant. | Disable the account **and** revoke its sessions. |
| Okta | Once the person is deactivated or suspended (reported, not in Okta's reference). The default refresh token lives without limit with a seven-day idle expiry, which the re-check keeps alive. | Deactivate or suspend the person. |
| Google | Suspending an account is not documented to revoke a third party's refresh token, and Google sends no groups claim. | Suspend the person at Google **and** disable them in Omniglass. |

The model, and what is deferred (SCIM deprovisioning, several providers at once, provisioning
and an enforce mode for everyone but owners), is
[ADR-2361](/developer/architecture/decisions/adr-2361/).
Mapping a provider's groups to Omniglass groups is built: see
[identity provider groups](/admin-guide/access/roles/#identity-provider-groups).

## Limits today

- **Bundled Postgres is for previews.** It is an `emptyDir` and loses its data on a pod restart, and the install notes do not warn about it; only the chart's `values.yaml` comments call it a disposable preview. Tracked in [#1291](https://github.com/hyperscaleav/omniglass/issues/1291).
- **Readiness is process-level.** The server's readiness probe (`/api/v1/healthz`) checks that the process answers and the database responds, not the bus or the landing pool, so a rollout does not wait on them. Tracked in [#1290](https://github.com/hyperscaleav/omniglass/issues/1290).
- **No measured resource profiles.** The chart ships one fixed default `server.resources` (a 64Mi request, a 256Mi limit), not profiles sized from measurement, and the connection pool is capped only by `pool_max_conns` in your DSN (pgx's default otherwise). Size the database as above and watch the server's own memory. Tracked in [#1293](https://github.com/hyperscaleav/omniglass/issues/1293).
- **No chart hardening, and no built-in TLS for the console and API.** The chart has no optional network policy or restricted pod security. The server serves the console and API over plain HTTP and verifies no client certificate, so terminate TLS for them at your ingress or proxy. The outposts' connection is the exception: it is always TLS, so pass it through. Tracked in [#1294](https://github.com/hyperscaleav/omniglass/issues/1294) and [#1295](https://github.com/hyperscaleav/omniglass/issues/1295).
- **Broad trusted-proxy default.** `OMNIGLASS_TRUSTED_PROXIES` defaults to loopback and private ranges, and the chart does not declare its ingress range, so set it explicitly behind a proxy. Tracked in [#1231](https://github.com/hyperscaleav/omniglass/issues/1231).
