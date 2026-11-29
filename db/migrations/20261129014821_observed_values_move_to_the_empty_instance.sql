-- migrate:up
-- #2885 (ADR-2877 point 2, the architect's backfill ruling of 2026-11-29): a
-- plain driver value is the component's own, so it lives at the empty
-- instance with the endpoint that observed it in source. Before this, the
-- outpost lane stamped an un-instanced emit with its endpoint's name as its
-- instance (ADR-0456), so almost every observed series of a component is
-- instanced by a transport's name (an endpoint is named by its transport,
-- ADR-1133). This one-time data migration rewrites them in place, carrying
-- their history, and rebuilds the derived state keyed on them.
--
-- What moves: an observed series on a component whose instance names a
-- transport, of any key but an outpost-probe key (probekeys.OutpostOnly as of
-- this migration), which keeps its endpoint as its instance (ADR-2877 point
-- 1: a probe's value is about the endpoint, not observed by it). Its
-- instance becomes empty. A row whose source is empty or names a transport
-- (an endpoint) takes the endpoint, the instance it had, as its source; one
-- whose source is a push sender's own name (webex-cloud) keeps it, the
-- architect's ruling of 2026-11-29: the sender is its observer, and two
-- senders stay two series. Rows are
-- rewritten, never dropped: on the property lane each row in place; on the
-- metric lane each metric_series dimension row in place, its samples
-- untouched. Where two metric series land on one key (a series already at
-- the empty instance from that observer, or two series the rewrite folds
-- together), one survives (the series already at the key, else the lowest
-- id) and every other's samples, declared rows, trend hours and blocks move
-- onto it before it goes. A trend hour both hold sums its count and sum and
-- takes the wider min and max; its first and last stay the survivor's, the
-- only figures of the hour a merge cannot recover.
--
-- Derived state is rebuilt, not carried (the architect: no production
-- installs exist). An event rule's alarm open on a series that moves closes
-- now, audited as the platform with the reason "re-keyed by ADR-2877", which
-- the alarm's timeline reads; the rule's firings and pending streaks on the
-- old key go, so the rule raises afresh on the new key at the series' next
-- sample. A closed alarm is history and stays as it is. The health rollup is
-- the server's to compute, so a component whose alarm this closed is
-- recomputed at the next boot (storage.HealRekeyedHealth). A rule whose
-- criteria name an endpoint as the instance (instance == "http") names it as
-- the source (source == "http"), its version bumped.
--
-- Forward-only and idempotent: once it has run, no observed non-probe series
-- of a component has an instance naming a transport, and no criterion names
-- one as the instance, so a re-run moves, closes and rewrites nothing.

CREATE TEMPORARY TABLE og_rekey_transport (name text PRIMARY KEY) ON COMMIT DROP;
INSERT INTO og_rekey_transport (name) VALUES
  ('icmp'), ('tcp'), ('tls'), ('udp'), ('telnet'), ('ssh'), ('http'), ('https'),
  ('websocket'), ('wss'), ('snmp'), ('webhook');

CREATE TEMPORARY TABLE og_rekey_probe_key (name text PRIMARY KEY) ON COMMIT DROP;
INSERT INTO og_rekey_probe_key (name) VALUES
  ('collection-failed'), ('endpoint-authenticated'), ('endpoint-reachable'), ('endpoint-rejection'),
  ('endpoint-rejection-reason'), ('endpoint-responsive'), ('hold-expiry-count'), ('http-response-time'),
  ('icmp-reachable'), ('icmp-rtt-avg'), ('poll-cpu-time'), ('poll-due-count'), ('poll-duration'),
  ('poll-failure-count'), ('poll-held-count'), ('poll-skipped-count'), ('push-message-count'),
  ('push-unclaimed-count'), ('session-reason'), ('session-state'), ('snmp-response-time'),
  ('ssh-handshake-time'), ('ssh-host-key'), ('tcp-connect-time'), ('tcp-open'), ('telnet-response-time'),
  ('tls-certificate'), ('tls-certificate-days-left'), ('tls-certificate-expiry'), ('tls-handshake-time'),
  ('udp-response-time');

-- 1. The rules reading a key whose series move, and what they hold on the
-- old keys: done first, while those keys still name the old instances.
CREATE TEMPORARY TABLE og_rekey_rule ON COMMIT DROP AS
  SELECT r.id FROM public.event_rule r
  WHERE r.sample_key NOT IN (SELECT name FROM og_rekey_probe_key);

WITH closed AS (
  UPDATE public.alarm a SET cleared_at = now(), updated_at = now()
  WHERE a.cleared_at IS NULL
    AND a.raised_by_rule_id IN (SELECT id FROM og_rekey_rule)
    AND a.dedup_key LIKE 'rule:%'
    AND (CASE WHEN strpos(substr(a.dedup_key, 6), ':') = 0 THEN ''
         ELSE substr(substr(a.dedup_key, 6), strpos(substr(a.dedup_key, 6), ':') + 1) END)
        IN (SELECT name FROM og_rekey_transport)
  RETURNING a.id, a.component_id, a.dedup_key, a.cleared_at, a.raised_by_rule_id
)
INSERT INTO public.audit_log (verb, resource, resource_id, old, new)
SELECT 'update', 'alarm', c.id::text, jsonb_build_object('cleared_at', NULL),
  jsonb_build_object('component', comp.name, 'dedup_key', c.dedup_key, 'cleared_at', c.cleared_at,
    'raised_by_rule_id', c.raised_by_rule_id, 'Message', 're-keyed by ADR-2877', 'reason', 're-keyed by ADR-2877')
FROM closed c JOIN public.component comp ON comp.id = c.component_id;

DELETE FROM public.event_rule_firing f
WHERE f.rule_id IN (SELECT id FROM og_rekey_rule) AND f.instance IN (SELECT name FROM og_rekey_transport);
DELETE FROM public.event_rule_state s
WHERE s.rule_id IN (SELECT id FROM og_rekey_rule) AND s.instance IN (SELECT name FROM og_rekey_transport);

UPDATE public.event_rule r SET
  fire_criteria = CASE WHEN r.fire_criteria ? 'expr' THEN jsonb_set(r.fire_criteria, '{expr}', to_jsonb(
      regexp_replace(regexp_replace(r.fire_criteria->>'expr',
        '\minstance(\s*[!=]=\s*)"(icmp|tcp|tls|udp|telnet|ssh|http|https|websocket|wss|snmp|webhook)"', 'source\1"\2"', 'g'),
        '"(icmp|tcp|tls|udp|telnet|ssh|http|https|websocket|wss|snmp|webhook)"(\s*[!=]=\s*)instance\M', '"\1"\2source', 'g')))
    ELSE r.fire_criteria END,
  clear_criteria = CASE WHEN r.clear_criteria ? 'expr' THEN jsonb_set(r.clear_criteria, '{expr}', to_jsonb(
      regexp_replace(regexp_replace(r.clear_criteria->>'expr',
        '\minstance(\s*[!=]=\s*)"(icmp|tcp|tls|udp|telnet|ssh|http|https|websocket|wss|snmp|webhook)"', 'source\1"\2"', 'g'),
        '"(icmp|tcp|tls|udp|telnet|ssh|http|https|websocket|wss|snmp|webhook)"(\s*[!=]=\s*)instance\M', '"\1"\2source', 'g')))
    ELSE r.clear_criteria END,
  version = r.version + 1
WHERE r.id IN (SELECT id FROM og_rekey_rule)
  AND (coalesce(r.fire_criteria->>'expr', '') ~ '(\minstance\s*[!=]=\s*"(icmp|tcp|tls|udp|telnet|ssh|http|https|websocket|wss|snmp|webhook)")|("(icmp|tcp|tls|udp|telnet|ssh|http|https|websocket|wss|snmp|webhook)"\s*[!=]=\s*instance\M)'
    OR coalesce(r.clear_criteria->>'expr', '') ~ '(\minstance\s*[!=]=\s*"(icmp|tcp|tls|udp|telnet|ssh|http|https|websocket|wss|snmp|webhook)")|("(icmp|tcp|tls|udp|telnet|ssh|http|https|websocket|wss|snmp|webhook)"\s*[!=]=\s*instance\M)');

-- 2. The property lane: every row of a moving series, in place.
UPDATE public.property p SET instance = '',
  source = CASE WHEN p.source = '' OR p.source IN (SELECT name FROM og_rekey_transport) THEN p.instance ELSE p.source END
WHERE p.component_id IS NOT NULL AND p.provenance = 'observed'
  AND p.instance IN (SELECT name FROM og_rekey_transport)
  AND p.property_type_id NOT IN (SELECT t.id FROM public.property_type t WHERE t.name IN (SELECT name FROM og_rekey_probe_key));

-- 3. The metric lane: each moving series, and the series it lands on.
CREATE TEMPORARY TABLE og_rekey_series ON COMMIT DROP AS
  SELECT s.id,
    CASE WHEN s.source = '' OR s.source IN (SELECT name FROM og_rekey_transport) THEN s.instance ELSE s.source END AS target_source
  FROM public.metric_series s
  WHERE s.owner_kind = 'component' AND s.provenance = 'observed'
    AND s.instance IN (SELECT name FROM og_rekey_transport)
    AND s.metric_type_id NOT IN (SELECT t.id FROM public.metric_type t WHERE t.name IN (SELECT name FROM og_rekey_probe_key));

CREATE TEMPORARY TABLE og_rekey_fold ON COMMIT DROP AS
  WITH target AS (
    SELECT m.id, s.owner_id, s.metric_type_id, s.provenance, m.target_source, s.collector_outpost_id, s.source_conduit_id
    FROM og_rekey_series m JOIN public.metric_series s ON s.id = m.id
  )
  SELECT t.id, coalesce(
      (SELECT x.id FROM public.metric_series x
        WHERE x.owner_id = t.owner_id AND x.metric_type_id = t.metric_type_id AND x.instance = ''
          AND x.provenance = t.provenance AND x.source = t.target_source
          AND x.collector_outpost_id IS NOT DISTINCT FROM t.collector_outpost_id
          AND x.source_conduit_id IS NOT DISTINCT FROM t.source_conduit_id),
      min(t.id) OVER (PARTITION BY t.owner_id, t.metric_type_id, t.provenance, t.target_source,
        t.collector_outpost_id, t.source_conduit_id)) AS survivor
  FROM target t;

-- A folded series' samples, declared rows, trend hours, late-hour marks and
-- blocks move to its survivor; a trend hour or a block both hold merges, so
-- no tier loses a sample. A read skips the raw rows of a span a block covers,
-- so a raw row one side holds in a span only the other side has compacted
-- (a stray) joins that block, or it would be hidden once the two are one.
CREATE TEMPORARY TABLE og_rekey_stray ON COMMIT DROP AS
  SELECT DISTINCT ON (x.survivor, x.id) x.survivor, x.span_start, x.span, x.ts, x.id, x.value FROM (
    SELECT f.survivor, b.span_start, b.span, m.ts, m.id, m.value
    FROM og_rekey_fold f
    JOIN public.metric m ON m.series_id = f.id
    JOIN public.metric_block b ON b.series_id = f.survivor AND b.source_rule IS NULL AND b.source_rule_id IS NULL
      AND m.ts >= b.span_start AND m.ts < b.span_start + (CASE b.span WHEN 'hour' THEN interval '1 hour' WHEN 'day' THEN interval '1 day' ELSE interval '7 days' END)
    WHERE f.id <> f.survivor
      AND NOT EXISTS (SELECT 1 FROM public.metric_block o WHERE o.series_id = f.id
        AND m.ts >= o.span_start AND m.ts < o.span_start + (CASE o.span WHEN 'hour' THEN interval '1 hour' WHEN 'day' THEN interval '1 day' ELSE interval '7 days' END))
    UNION ALL
    SELECT f.survivor, b.span_start, b.span, m.ts, m.id, m.value
    FROM og_rekey_fold f
    JOIN public.metric m ON m.series_id = f.survivor
    JOIN public.metric_block b ON b.series_id = f.id AND b.source_rule IS NULL AND b.source_rule_id IS NULL
      AND m.ts >= b.span_start AND m.ts < b.span_start + (CASE b.span WHEN 'hour' THEN interval '1 hour' WHEN 'day' THEN interval '1 day' ELSE interval '7 days' END)
    WHERE f.id <> f.survivor
      AND NOT EXISTS (SELECT 1 FROM public.metric_block o WHERE o.series_id = f.survivor
        AND m.ts >= o.span_start AND m.ts < o.span_start + (CASE o.span WHEN 'hour' THEN interval '1 hour' WHEN 'day' THEN interval '1 day' ELSE interval '7 days' END))) x
  ORDER BY x.survivor, x.id, x.span_start;

UPDATE public.metric m SET series_id = f.survivor FROM og_rekey_fold f WHERE m.series_id = f.id AND f.id <> f.survivor;
UPDATE public.metric_declared d SET series_id = f.survivor FROM og_rekey_fold f WHERE d.series_id = f.id AND f.id <> f.survivor;

INSERT INTO public.metric_trend AS tr (series_id, hour, count, min, max, sum, first, last)
SELECT f.survivor, t.hour, t.count, t.min, t.max, t.sum, t.first, t.last
FROM public.metric_trend t JOIN og_rekey_fold f ON f.id = t.series_id AND f.id <> f.survivor
ON CONFLICT (series_id, hour) DO UPDATE SET count = tr.count + excluded.count,
  min = least(tr.min, excluded.min), max = greatest(tr.max, excluded.max), sum = tr.sum + excluded.sum;
INSERT INTO public.metric_trend_dirty (series_id, hour)
SELECT f.survivor, d.hour FROM public.metric_trend_dirty d JOIN og_rekey_fold f ON f.id = d.series_id AND f.id <> f.survivor
ON CONFLICT DO NOTHING;
DELETE FROM public.metric_trend_dirty d USING og_rekey_fold f WHERE d.series_id = f.id AND f.id <> f.survivor;

INSERT INTO public.metric_block AS bl (series_id, span_start, span, n, offset_ms, value, source_rule, source_rule_id, source_rule_version)
SELECT f.survivor, b.span_start, b.span, b.n, b.offset_ms, b.value, b.source_rule, b.source_rule_id, b.source_rule_version
FROM public.metric_block b JOIN og_rekey_fold f ON f.id = b.series_id AND f.id <> f.survivor
ON CONFLICT ON CONSTRAINT metric_block_key DO UPDATE SET
  n = bl.n + excluded.n,
  offset_ms = (SELECT array_agg(u.o ORDER BY u.o, u.k, u.i) FROM (
      SELECT a.o, 0 AS k, a.i FROM unnest(bl.offset_ms) WITH ORDINALITY AS a(o, i)
      UNION ALL SELECT b.o, 1, b.i FROM unnest(excluded.offset_ms) WITH ORDINALITY AS b(o, i)) u),
  value = (SELECT array_agg(u.v ORDER BY u.o, u.k, u.i) FROM (
      SELECT a.o, a.v, 0 AS k, a.i FROM unnest(bl.offset_ms, bl.value) WITH ORDINALITY AS a(o, v, i)
      UNION ALL SELECT b.o, b.v, 1, b.i FROM unnest(excluded.offset_ms, excluded.value) WITH ORDINALITY AS b(o, v, i)) u);

UPDATE public.metric_block bl SET
  n = bl.n + (SELECT count(*) FROM og_rekey_stray x WHERE x.survivor = bl.series_id AND x.span_start = bl.span_start AND x.span = bl.span),
  offset_ms = (SELECT array_agg(u.o ORDER BY u.o, u.k, u.i) FROM (
      SELECT a.o, 0 AS k, a.i FROM unnest(bl.offset_ms) WITH ORDINALITY AS a(o, i)
      UNION ALL SELECT (extract(epoch FROM x.ts - x.span_start) * 1000)::integer, 1, x.id FROM og_rekey_stray x
        WHERE x.survivor = bl.series_id AND x.span_start = bl.span_start AND x.span = bl.span) u),
  value = (SELECT array_agg(u.v ORDER BY u.o, u.k, u.i) FROM (
      SELECT a.o, a.v, 0 AS k, a.i FROM unnest(bl.offset_ms, bl.value) WITH ORDINALITY AS a(o, v, i)
      UNION ALL SELECT (extract(epoch FROM x.ts - x.span_start) * 1000)::integer, x.value, 1, x.id FROM og_rekey_stray x
        WHERE x.survivor = bl.series_id AND x.span_start = bl.span_start AND x.span = bl.span) u)
WHERE bl.source_rule IS NULL AND bl.source_rule_id IS NULL
  AND EXISTS (SELECT 1 FROM og_rekey_stray x WHERE x.survivor = bl.series_id AND x.span_start = bl.span_start AND x.span = bl.span);

DELETE FROM public.metric_series s USING og_rekey_fold f WHERE s.id = f.id AND f.id <> f.survivor;

UPDATE public.metric_series s SET instance = '', source = m.target_source
FROM og_rekey_series m JOIN og_rekey_fold f ON f.id = m.id AND f.id = f.survivor
WHERE s.id = m.id;

-- migrate:down
-- Forward-only: the rewrite keeps no record of which rows it moved, so there
-- is nothing to undo it from.
