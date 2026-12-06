---
title: "The embedded bus members cluster over authenticated routes, and the partition count is one stored setting"
date: 2026-12-05
status: "Accepted; superseded in part by [ADR-3302](/developer/architecture/decisions/adr-3302/) (point 7, the stored partition count) and [ADR-3302.2](/developer/architecture/decisions/adr-3302-2/) (points 4 and 5, the replica count and the wait for JetStream)"
summary: "Each server's embedded NATS member joins the others as one cluster over routes, secured by a shared cluster secret (TLS on routes is deferred), with streams and buckets at 1, 3 or 5 replicas and a boot that waits for JetStream to elect a leader. Outposts learn the other members from the cluster's gossip, or are handed one load-balanced address. The ingest partition count is the `ingest.partitions` setting, one value in Postgres for the deployment. An external NATS cluster is a later option, not built."
refs: [3267, 3218, 3260]
---

- **Date:** 2026-12-05 | **Status:** Accepted; superseded in part by [ADR-3302](/developer/architecture/decisions/adr-3302/) (point 7) and [ADR-3302.2](/developer/architecture/decisions/adr-3302-2/) (points 4 and 5) | **Pages:** [messaging](/developer/architecture/messaging/), [scaling](/developer/architecture/scaling/), [where state lives](/developer/architecture/state-placement/), [production](/deployment/production/)
- **Decision:**
  1. **The embedded members cluster.** Setting `OMNIGLASS_BUS_CLUSTER_ADDR` makes a server's embedded
     NATS member listen for routes and join the members named in `OMNIGLASS_BUS_ROUTES` (the others, or one
     seed) as one cluster. Empty runs a single member exactly as before. An external NATS cluster the
     servers connect to is documented as a later option and is not built: the embedded members keep the
     "no broker to run" property, and a deployment needs no second system to operate.
  2. **A clustered member has a stable unique name.** `OMNIGLASS_SERVER_NAME` is the member's name in the
     cluster and must be unique and stable across restarts; the cluster's own name is
     `OMNIGLASS_BUS_CLUSTER_NAME` (default `omniglass`).
  3. **Routes authenticate by a shared secret.** Every route presents `OMNIGLASS_BUS_CLUSTER_SECRET`
     and every member demands it, so a member with the wrong secret cannot join; the secret is required
     whenever the member is clustered. TLS on routes is deferred to #3293, so the route network must be
     private until it lands.
  4. **The replica count is 1, 3 or 5, and above 1 only in a cluster.** JetStream replication needs a
     majority, so two members tolerate no failure and a replica count above one on a single member would
     promise what it cannot give: `OMNIGLASS_BUS_REPLICAS` outside 1, 3 and 5, or above 1 without a
     cluster, fails the boot. `OG_TELEMETRY` takes the count.
     **Superseded by [ADR-3302.2](/developer/architecture/decisions/adr-3302-2/):** the cluster is core
     NATS, the replica count is removed, and two servers suffice.
  5. **A clustered boot waits for JetStream.** A member booting ahead of its peers cannot elect a leader
     yet, so a clustered member retries with backoff for up to two minutes rather than refusing to start;
     a single member tries once, as before.
     **Superseded by [ADR-3302.2](/developer/architecture/decisions/adr-3302-2/):** a clustered member
     runs no JetStream, so its boot waits for no one.
  6. **Outposts discover the cluster.** The claim exchange still hands an outpost one URL; the outpost
     learns the other members from the cluster's own server gossip and reconnects through another when
     its member dies, its spool's batches landing once each. `OMNIGLASS_BUS_CLIENT_ADVERTISE=none` gossips
     no client address, for outposts that reach the servers through one load-balanced address and must
     not be told member addresses they cannot reach.
  7. **The partition count is one stored setting** (ruled 2026-12-05). The ingest lane count is the
     `ingest.partitions` platform setting, one value in Postgres for the deployment, seeded by the
     first server to boot from the now deprecated `OMNIGLASS_INGEST_PARTITIONS`; a change applies at the
     next restart of every server. Every server therefore agrees on how outposts map to lanes.
     **Superseded by [ADR-3302](/developer/architecture/decisions/adr-3302/):** the lanes are gone, the
     setting is removed, and each server sizes its own landing pool from its database pool.
- **Context:** the first slice of decision 1 of #3218 (#3267), after #3260 settled that the bus is
  where non-durable state lives ([ADR-3216](/developer/architecture/decisions/adr-3216/)) and so
  must survive a member. Two servers computing the lane count from their own environment could disagree
  and split one outpost's batches across lanes, losing their order, so the count moved to the database.
  Not chosen: an external NATS cluster now (a second system to run and secure before the embedded
  cluster is proven); mTLS on routes now (a shared secret closes the open-join hole today and the
  certificates need an issuance story, #3293); and letting the running stream decide the partition
  count (a restarted server would trust whatever the stream last held, so a stale value outlives a
  change and a fresh stream has no value to read).
