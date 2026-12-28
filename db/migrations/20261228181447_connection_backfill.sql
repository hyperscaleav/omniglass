-- migrate:up

-- #3752: today's power, network and signal links become connections. Each row
-- of component_dependency becomes one connection with its id, ends, port and
-- creation time. A host link stays where it is and is copied into the derived
-- table. Running this again changes nothing: a row it moved is gone from the
-- old table.
--
-- Nothing may write a link between the copy and the delete, or it would be lost.
LOCK TABLE public.component_dependency IN SHARE ROW EXCLUSIVE MODE;

-- The connections need the catalog rows they name, and the boot seed has not
-- run yet, so the rows are written here with their names as of this release.
-- The boot seed owns them from its next run on.
INSERT INTO public.connection_medium (name) VALUES
  ('cat6'), ('hdmi'), ('power-cord'), ('rs232'), ('speaker-wire')
ON CONFLICT DO NOTHING;
INSERT INTO public.connection_protocol (name) VALUES
  ('ac_power'), ('audio'), ('host'), ('network'), ('poe'), ('rs232_control'), ('video')
ON CONFLICT DO NOTHING;
INSERT INTO public.connection_kind (name, medium, reached_through) VALUES
  ('hdmi-cable', 'hdmi', false),
  ('network-link', 'cat6', true),
  ('power-cord', 'power-cord', false),
  ('rs232-control', 'rs232', false),
  ('speaker-wire', 'speaker-wire', false)
ON CONFLICT DO NOTHING;
INSERT INTO public.connection_kind_protocol (kind, protocol, direction, provider) VALUES
  ('hdmi-cable', 'audio', 'forward', 'from'),
  ('hdmi-cable', 'video', 'forward', 'from'),
  ('network-link', 'network', 'both', 'from'),
  ('power-cord', 'ac_power', 'forward', 'from'),
  ('rs232-control', 'rs232_control', 'both', 'from'),
  ('speaker-wire', 'audio', 'forward', 'from')
ON CONFLICT DO NOTHING;

-- An alarm that was put down to a control link's source loses that cause,
-- since such a link no longer explains a missing signal. The rule sweep checks
-- the marked components and tells people about an alarm left on its own.
INSERT INTO public.alarm_root_recheck_due (component_id)
SELECT DISTINCT component_id FROM public.component_dependency WHERE kind = 'signal' AND signal = 'control';

INSERT INTO public.connection_relationship (id, from_component_id, from_port, to_component_id, kind, medium, reached_through, created_at)
SELECT d.id, d.upstream_id, coalesce(d.outlet, d.port), d.component_id, k.name, k.medium, k.reached_through, d.created_at
FROM public.component_dependency d
JOIN public.connection_kind k ON k.name = CASE d.kind
    WHEN 'power' THEN 'power-cord'
    WHEN 'path' THEN 'network-link'
    WHEN 'signal' THEN CASE d.signal WHEN 'media' THEN 'hdmi-cable' WHEN 'audio' THEN 'speaker-wire' WHEN 'control' THEN 'rs232-control' END
  END;

INSERT INTO public.connection_relationship_protocol (connection_id, protocol, direction, provider)
SELECT d.id, p.protocol, p.direction, p.provider
FROM public.component_dependency d
JOIN public.connection_relationship c ON c.id = d.id
JOIN public.connection_kind_protocol p ON p.kind = c.kind;

INSERT INTO public.connection_claim (connection_id, source)
SELECT c.id, 'backfill' FROM public.component_dependency d JOIN public.connection_relationship c ON c.id = d.id;

INSERT INTO public.connection_edge (connection_id, protocol, provider_component_id, provider_port, dependent_component_id, dependent_port, reached_through)
SELECT c.id, p.protocol, c.from_component_id, c.from_port, c.to_component_id, c.to_port, c.reached_through
FROM public.component_dependency d
JOIN public.connection_relationship c ON c.id = d.id
JOIN public.connection_relationship_protocol p ON p.connection_id = c.id AND p.provider = 'from';

INSERT INTO public.connection_edge (host_dependency_id, protocol, provider_component_id, dependent_component_id, reached_through)
SELECT d.id, 'host', d.upstream_id, d.component_id, false
FROM public.component_dependency d WHERE d.kind = 'host'
ON CONFLICT DO NOTHING;

DELETE FROM public.component_dependency WHERE kind <> 'host';

-- The alarm reads walk this table from the first minute, so the planner needs
-- to know its size before the next autovacuum.
ANALYZE public.connection_edge;

-- migrate:down

-- Each live connection the old table can hold goes back to it. One that ended
-- does not: the old table kept no such row, and the audit log has it.
INSERT INTO public.component_dependency (id, component_id, upstream_id, kind, outlet, port, signal, created_at)
SELECT c.id, c.to_component_id, c.from_component_id,
  CASE c.kind WHEN 'power-cord' THEN 'power' WHEN 'network-link' THEN 'path' ELSE 'signal' END,
  CASE WHEN c.kind = 'power-cord' THEN c.from_port END,
  CASE WHEN c.kind = 'network-link' THEN c.from_port END,
  CASE c.kind WHEN 'hdmi-cable' THEN 'media' WHEN 'speaker-wire' THEN 'audio' WHEN 'rs232-control' THEN 'control' END,
  c.created_at
FROM public.connection_relationship c
WHERE c.ended_at IS NULL
  AND c.kind IN ('power-cord', 'network-link', 'hdmi-cable', 'speaker-wire', 'rs232-control')
  AND (c.kind <> 'power-cord' OR c.from_port IS NOT NULL)
  AND EXISTS (SELECT 1 FROM public.connection_edge e WHERE e.connection_id = c.id AND e.provider_component_id = c.from_component_id)
ORDER BY c.created_at, c.id
ON CONFLICT DO NOTHING;
DELETE FROM public.connection_edge;
DELETE FROM public.connection_relationship;
