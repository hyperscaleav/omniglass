-- migrate:up

-- A one-time backfill (#4186). The upgrade from 0.2.0 named the record of a
-- metric series where the service had one link to the component or system
-- (20261223183001). It counted the links there were by then. On 0.2.0 a link was
-- an identity binding, and one that was deleted, or pointed at something else,
-- never became a link. So what an older record had reported was filed under the
-- newer one, and purging the newer one's link took it off the component.
--
-- This takes the record's name off each such series. No sample moves and none
-- goes. A series that names no record stays on its component when a link is
-- purged, and what the service reports next starts a series beside it. Where it
-- cannot be known that there was no older record, the name goes too.
--
-- The audit log still has every binding there was, by name: its service, its
-- key and value, and what it was on. Each read of the log is of the whole of it,
-- never one per link: with 300,000 series, 5,000 links and a million audit rows
-- all of this took 3 seconds on a test machine. Running it twice changes nothing
-- more.

-- The links that were bindings. A link keeps its binding's id, so the audit rows
-- of the binding name it. One with no such row, that no audit row says was made
-- since, may have been one: the row that would say so is missing (told false). A
-- binding became a link by a person or by the seed, never by a match.
CREATE TEMPORARY TABLE was_binding ON COMMIT DROP AS
SELECT l.*, coalesce(c.created_at, y.created_at) AS subject_made, a.id IS NOT NULL AS told, coalesce(a.changed, false) AS changed
FROM (
  SELECT id, upstream_component_id AS service_id, coalesce(downstream_component_id, downstream_system_id) AS subject_id, key_id, value, by FROM public.manages_relationship
  UNION ALL
  SELECT id, upstream_component_id, downstream_system_id, key_id, value, by FROM public.schedules_relationship
) l
LEFT JOIN public.component c ON c.id = l.subject_id
LEFT JOIN public.system y ON y.id = l.subject_id
LEFT JOIN (SELECT resource_id AS id, bool_or(verb <> 'create') AS changed FROM public.audit_log
  WHERE resource = 'identity_binding' GROUP BY resource_id) a ON a.id = l.id::text
LEFT JOIN (SELECT DISTINCT resource_id AS id FROM public.audit_log WHERE resource = 'relationship' AND verb = 'create') m ON m.id = l.id::text
WHERE a.id IS NOT NULL OR (l.by IN ('hand', 'seed') AND m.id IS NULL);

-- Every binding the log has, on each thing it was ever on, by the names of the
-- time. One that was only ever made, and is a link now, is on what that link says.
CREATE TEMPORARY TABLE old_binding ON COMMIT DROP AS
SELECT DISTINCT i.image ->> 'conduit' AS service, i.image ->> 'owner_kind' AS kind, i.image ->> 'owner' AS subject, i.image ->> 'key' AS key, i.image ->> 'value' AS value
FROM public.audit_log a
CROSS JOIN LATERAL (VALUES (a.old), (a.new)) i(image)
LEFT JOIN was_binding w ON w.id::text = a.resource_id
WHERE a.resource = 'identity_binding' AND i.image IS NOT NULL AND (w.id IS NULL OR w.changed);

-- What the services and subjects of those links are called, and were called
-- before a rename. Two in different places may share a name, and then either may
-- be the one meant.
CREATE TEMPORARY TABLE ever_called ON COMMIT DROP AS
SELECT 'component' AS kind, id, name FROM public.component WHERE id IN (SELECT service_id FROM was_binding UNION SELECT subject_id FROM was_binding)
UNION
SELECT 'system', id, name FROM public.system WHERE id IN (SELECT subject_id FROM was_binding)
UNION
SELECT a.resource, w.id, a.old ->> 'Name' FROM public.audit_log a
JOIN (SELECT service_id AS id FROM was_binding UNION SELECT subject_id FROM was_binding) w ON w.id::text = a.resource_id
WHERE a.resource IN ('component', 'system') AND a.old ->> 'Name' <> a.new ->> 'Name';
ANALYZE was_binding;
ANALYZE old_binding;
ANALYZE ever_called;

-- The links whose subject the service has, or may have, reported on under
-- another record. beside is that another one is a link now as well: the
-- upgrade named no series there, so any that names a record came later and is
-- right.
CREATE TEMPORARY TABLE in_doubt ON COMMIT DROP AS
WITH pair AS (
  SELECT service_id, subject_id FROM was_binding GROUP BY service_id, subject_id HAVING count(DISTINCT (key_id, value)) > 1
), bound AS (
  -- Grouped first: many of one name are read once, not once for each other.
  SELECT service, kind, subject, count(*) AS records, min(key) AS key, min(value) AS value FROM old_binding GROUP BY service, kind, subject
), before AS (
  SELECT DISTINCT w.id FROM was_binding w
  JOIN public.property_type k ON k.id = w.key_id
  JOIN ever_called t ON t.id = w.subject_id
  JOIN ever_called s ON s.kind = 'component' AND s.id = w.service_id
  JOIN bound o ON o.service = s.name AND o.kind = t.kind AND o.subject = t.name
  WHERE o.records > 1 OR (o.key, o.value) <> (k.name, w.value)
)
SELECT w.id, w.subject_id, r.id AS record_id, p.subject_id IS NOT NULL AS beside
FROM was_binding w
JOIN public.service_record r ON r.service_id = w.service_id AND r.key_id = w.key_id AND r.value = w.value
LEFT JOIN pair p ON p.service_id = w.service_id AND p.subject_id = w.subject_id
LEFT JOIN before b ON b.id = w.id
WHERE p.subject_id IS NOT NULL OR b.id IS NOT NULL OR NOT w.told
  -- The log does not go back to when this could first be linked.
  OR w.subject_made < (SELECT min(ts) FROM public.audit_log);
ANALYZE in_doubt;

-- On an install already on 0.3.0 the series may hold what this record reported
-- since, beside what the older one did. The two cannot be told apart, so it all
-- stays on the component. A series the service started with no name is there
-- first where the upgrade named none.
UPDATE public.metric_series s SET record_id = NULL
FROM in_doubt d
WHERE s.record_id = d.record_id AND s.owner_id = d.subject_id AND NOT d.beside
  AND NOT EXISTS (SELECT 1 FROM public.metric_series n WHERE n.owner_id = s.owner_id AND n.metric_type_id = s.metric_type_id AND n.instance = s.instance
    AND n.provenance = s.provenance AND n.source = s.source AND n.collector_outpost_id IS NOT DISTINCT FROM s.collector_outpost_id
    AND n.upstream_component_id = s.upstream_component_id AND n.record_id IS NULL);

-- The upgrade also gave each link the time of the newest value its service had
-- on the subject, whichever record sent it. Where that may be another's, the
-- link has not reported until it does. The time is the upgrade's own when it is
-- from before it, which is when the record was given its id.
DELETE FROM public.manages_relationship_live l USING in_doubt d
WHERE l.relationship_id = d.id AND l.last_reported_at < uuid_extract_timestamp(d.record_id);

-- A reading that names no record counts as current only through a link that was
-- there when it was reported. So one from before its link does no more, and what
-- a rule holds on it must go. This is how a component or system is asked to have
-- its rules look again (20261223183001), which the server does within seconds of
-- starting. A link made on 0.3.0 may hold up an older reading as well, so what
-- any live link is on is asked.
INSERT INTO public.record_value_move (lane, component_id, system_id)
SELECT 'rules', l.component_id, l.system_id FROM (
  SELECT downstream_component_id AS component_id, downstream_system_id AS system_id FROM public.manages_relationship WHERE ended_at IS NULL
  UNION
  SELECT NULL, downstream_system_id FROM public.schedules_relationship WHERE ended_at IS NULL
) l
WHERE num_nonnulls(l.component_id, l.system_id) = 1
  AND NOT EXISTS (SELECT 1 FROM public.record_value_move m WHERE m.lane = 'rules' AND coalesce(m.component_id, m.system_id) = coalesce(l.component_id, l.system_id));

-- migrate:down

-- Nothing to take back: a series that names no record is one the schema before
-- this has too, and which name it had was a guess.
SELECT 1;
