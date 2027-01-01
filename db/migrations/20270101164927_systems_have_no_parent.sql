-- migrate:up

-- A system has no parent any more (#4588). Each parent becomes a membership of
-- the same two systems, made when the inner system was made. A system is then
-- reached only through a role on it or on a location it is in. Every change is
-- in the audit log, and a second run finds no column and does nothing.

-- A system's name with the outer system's in front, as long as a name may be.
-- The outer part is cut first, and n past 1 ends the name.
CREATE OR REPLACE FUNCTION pg_temp.system_name_in(outer_name text, stem text, n bigint) RETURNS text
LANGUAGE sql IMMUTABLE AS $f$
  SELECT CASE WHEN head = '' THEN rtrim(left(stem, 100 - length(suffix)), '-') ELSE head || '-' || stem END || suffix
  FROM (SELECT suffix, rtrim(left(outer_name, greatest(0, 99 - length(stem) - length(suffix))), '-') AS head
    FROM (SELECT CASE WHEN n > 1 THEN '-' || n ELSE '' END AS suffix) s) h
$f$;

DO $upgrade$
DECLARE
  level integer;
BEGIN
  IF NOT EXISTS (SELECT 1 FROM information_schema.columns
      WHERE table_schema = 'public' AND table_name = 'system' AND column_name = 'parent_id') THEN
    RETURN;
  END IF;

  -- Every parent, and every system above each inner one.
  CREATE TEMPORARY TABLE sp_edge ON COMMIT DROP AS
  SELECT id AS inner_id, parent_id AS outer_id, created_at FROM public.system WHERE parent_id IS NOT NULL;
  CREATE UNIQUE INDEX ON sp_edge (inner_id);

  CREATE TEMPORARY TABLE sp_above ON COMMIT DROP AS
  WITH RECURSIVE up(inner_id, above_id, depth) AS (
    SELECT inner_id, outer_id, 1 FROM sp_edge
    UNION ALL
    SELECT up.inner_id, e.outer_id, up.depth + 1 FROM up JOIN sp_edge e ON e.inner_id = up.above_id
  ) CYCLE above_id SET looped USING path
  SELECT inner_id, above_id, depth FROM up WHERE NOT looped AND above_id <> inner_id;
  CREATE INDEX ON sp_above (inner_id, depth);
  ANALYZE sp_edge;
  ANALYZE sp_above;

  -- A system with no location is shown at that of the nearest system above it
  -- with one. It is written on it, so a role on that location still reaches it.
  CREATE TEMPORARY TABLE sp_placed ON COMMIT DROP AS
  SELECT DISTINCT ON (a.inner_id) a.inner_id, s.location_id, s.id AS above_id
  FROM sp_above a
  JOIN public.system i ON i.id = a.inner_id AND i.location_id IS NULL
  JOIN public.system s ON s.id = a.above_id AND s.location_id IS NOT NULL
  ORDER BY a.inner_id, a.depth;

  UPDATE public.system s SET location_id = p.location_id, updated_at = now()
  FROM sp_placed p WHERE s.id = p.inner_id;

  INSERT INTO public.audit_log (verb, resource, resource_id, old, new)
  SELECT 'update', 'system', p.inner_id::text, jsonb_build_object('location_id', NULL),
    jsonb_build_object('upgrade', 'systems-without-parents', 'what', 'location',
      'value', l.name, 'location_id', p.location_id, 'from', p.above_id, 'from_name', s.name)
  FROM sp_placed p
  JOIN public.location l ON l.id = p.location_id
  JOIN public.system s ON s.id = p.above_id;

  -- A parent that is already a membership stays one membership. One that would
  -- close a loop with the memberships is dropped, one a round until none does.
  CREATE TEMPORARY TABLE sp_new ON COMMIT DROP AS
  SELECT e.inner_id, e.outer_id, e.created_at FROM sp_edge e
  WHERE NOT EXISTS (SELECT 1 FROM public.membership_relationship m
    WHERE m.downstream_system_id = e.outer_id AND m.upstream_system_id = e.inner_id);

  LOOP
    CREATE TEMPORARY TABLE sp_graph AS
    SELECT outer_id AS holder, inner_id AS held FROM sp_new
    UNION
    SELECT downstream_system_id, upstream_system_id FROM public.membership_relationship
    WHERE upstream_system_id IS NOT NULL;
    CREATE INDEX ON sp_graph (holder);
    ANALYZE sp_graph;

    -- The parents whose inner system already holds the outer one.
    CREATE TEMPORARY TABLE sp_loop AS
    WITH RECURSIVE walk(start, id) AS (
      SELECT inner_id, inner_id FROM sp_new
      UNION
      SELECT w.start, g.held FROM walk w JOIN sp_graph g ON g.holder = w.id
    )
    SELECT n.inner_id, n.outer_id FROM sp_new n
    WHERE EXISTS (SELECT 1 FROM walk w WHERE w.start = n.inner_id AND w.id = n.outer_id)
    ORDER BY n.inner_id LIMIT 1;

    INSERT INTO public.audit_log (verb, resource, resource_id, old, new)
    SELECT 'update', 'system', l.inner_id::text, jsonb_build_object('parent_id', l.outer_id),
      jsonb_build_object('upgrade', 'systems-without-parents', 'what', 'loop',
        'name', i.name, 'from', l.outer_id, 'from_name', o.name)
    FROM sp_loop l JOIN public.system i ON i.id = l.inner_id JOIN public.system o ON o.id = l.outer_id;

    DELETE FROM sp_new n USING sp_loop l WHERE n.inner_id = l.inner_id;
    level := (SELECT count(*) FROM sp_loop);
    DROP TABLE sp_graph, sp_loop;
    EXIT WHEN level = 0;
  END LOOP;

  WITH made AS (
    INSERT INTO public.membership_relationship (downstream_system_id, upstream_system_id, by, created_at)
    SELECT outer_id, inner_id, 'hand', created_at FROM sp_new
    ON CONFLICT DO NOTHING
    RETURNING id, downstream_system_id, upstream_system_id
  )
  INSERT INTO public.audit_log (verb, resource, resource_id, new)
  SELECT 'create', 'relationship', m.id::text, jsonb_build_object('upgrade', 'systems-without-parents',
    'what', 'member', 'id', m.id, 'system_id', m.downstream_system_id, 'system_name', o.name,
    'member_system_id', m.upstream_system_id, 'member_name', i.name)
  FROM made m
  JOIN public.system o ON o.id = m.downstream_system_id
  JOIN public.system i ON i.id = m.upstream_system_id;

  -- What a system holds is read by its rules, so each one that gained a member
  -- or a location runs them again.
  CREATE TEMPORARY TABLE sp_changed ON COMMIT DROP AS
  SELECT outer_id AS id FROM sp_new UNION SELECT inner_id FROM sp_placed;

  INSERT INTO public.system_event_rule_due (system_id, by_change)
  SELECT s.id, true FROM sp_changed p JOIN public.system s ON s.id = p.id
  WHERE EXISTS (SELECT 1 FROM public.system_event_rule_binding b
      WHERE b.platform OR b.system_id = s.id OR b.standard_id = s.standard_id)
    OR EXISTS (SELECT 1 FROM public.system_event_rule_firing f WHERE f.system_id = s.id);

  INSERT INTO public.system_calc_rule_pending (rule_id, system_id)
  SELECT r.id, s.id FROM sp_changed p
  JOIN public.system s ON s.id = p.id
  JOIN public.system_calc_rule r ON r.enabled
  WHERE EXISTS (SELECT 1 FROM public.system_calc_rule_binding b
    WHERE b.rule_id = r.id AND (b.system_id = s.id OR b.standard_id = s.standard_id))
  ON CONFLICT ON CONSTRAINT system_calc_rule_pending_key DO NOTHING;

  INSERT INTO public.location_health_recount_due (location_id)
  SELECT DISTINCT s.location_id FROM sp_edge e JOIN public.system s ON s.id = e.inner_id
  WHERE s.location_id IS NOT NULL
  ON CONFLICT (location_id) DO NOTHING;

  -- Each role that reached an inner system through a system above it, and the
  -- roles on its location that still reach it. Roles are not copied.
  WITH RECURSIVE at(inner_id, location_id) AS (
    SELECT e.inner_id, s.location_id FROM sp_edge e JOIN public.system s ON s.id = e.inner_id
    WHERE s.location_id IS NOT NULL
    UNION
    SELECT at.inner_id, l.parent_id FROM at JOIN public.location l ON l.id = at.location_id
    WHERE l.parent_id IS NOT NULL
  ), reached AS (
    SELECT DISTINCT ON (g.user_id, g.group_id, g.role_id, a.inner_id)
      g.user_id, g.group_id, g.role_id, a.inner_id, a.above_id
    FROM sp_above a
    JOIN public.user_grant g ON g.scope_kind = 'system' AND g.scope_id = a.above_id::text AND g.scope_op <> 'self'
    ORDER BY g.user_id, g.group_id, g.role_id, a.inner_id, a.depth
  ), located AS (
    SELECT g.user_id, g.group_id, a.inner_id, jsonb_agg(DISTINCT jsonb_build_object('role', ro.name, 'location', l.name)) AS roles
    FROM at a
    JOIN public.user_grant g ON g.scope_kind = 'location' AND g.scope_id = a.location_id::text AND g.scope_op <> 'self'
    JOIN public.role ro ON ro.id = g.role_id
    JOIN public.location l ON l.id = a.location_id
    GROUP BY g.user_id, g.group_id, a.inner_id
  )
  INSERT INTO public.audit_log (verb, resource, resource_id, new)
  SELECT 'update', 'system', r.inner_id::text, jsonb_build_object('upgrade', 'systems-without-parents',
    'what', 'lost_reach', 'name', i.name, 'from', r.above_id, 'from_name', o.name,
    'user_id', r.user_id, 'user', coalesce(h.username, mc.name), 'group_id', r.group_id, 'group', ug.name,
    'role', ro.name, 'location_roles', coalesce(c.roles, '[]'::jsonb))
  FROM reached r
  JOIN public.system i ON i.id = r.inner_id
  JOIN public.system o ON o.id = r.above_id
  JOIN public.role ro ON ro.id = r.role_id
  LEFT JOIN public.person h ON h.user_id = r.user_id
  LEFT JOIN public.machine mc ON mc.user_id = r.user_id
  LEFT JOIN public.user_group ug ON ug.id = r.group_id
  LEFT JOIN located c ON c.inner_id = r.inner_id
    AND c.user_id IS NOT DISTINCT FROM r.user_id AND c.group_id IS NOT DISTINCT FROM r.group_id;

  -- A system is placed where it says it is, and matching reads no parent.
  CREATE OR REPLACE FUNCTION public.system_place(of uuid) RETURNS uuid
  LANGUAGE sql STABLE AS $f$
    SELECT location_id FROM public.system WHERE id = of
  $f$;

  CREATE OR REPLACE FUNCTION public.match_due_system() RETURNS trigger
  LANGUAGE plpgsql AS $f$
  BEGIN
    INSERT INTO public.match_due (system_id, component_id)
    SELECT NEW.id, NULL::uuid
    UNION ALL
    SELECT NULL::uuid, m.upstream_component_id FROM public.membership_relationship m
    WHERE m.downstream_system_id = NEW.id AND m.upstream_component_id IS NOT NULL;
    RETURN NULL;
  END
  $f$;

  DROP TRIGGER IF EXISTS match_due_system ON public.system;
  CREATE TRIGGER match_due_system AFTER UPDATE OF location_id ON public.system
    FOR EACH ROW WHEN (OLD.location_id IS DISTINCT FROM NEW.location_id)
    EXECUTE FUNCTION public.match_due_system();

  -- The column goes, and with it the indexes that name it. The names are made
  -- to differ at each location before the new ones are built.
  DROP INDEX IF EXISTS public.system_parent_name_key;
  DROP INDEX IF EXISTS public.system_location_name_key;
  DROP INDEX IF EXISTS public.system_orphan_name_key;
  ALTER TABLE public.system DROP COLUMN parent_id;

  -- The inner systems whose name another system at the same location holds. A
  -- name the platform made is made again, without its number.
  CREATE TEMPORARY TABLE sp_name ON COMMIT DROP AS
  SELECT s.id, s.location_id, s.name AS was, e.outer_id, s.name_generated,
    CASE WHEN s.name_generated AND s.ordinal > 1
      THEN regexp_replace(s.name, '-' || s.ordinal || '$', '') ELSE s.name END AS stem,
    coalesce((SELECT max(a.depth) FROM sp_above a WHERE a.inner_id = s.id), 1) AS depth,
    NULL::bigint AS n, NULL::text AS name
  FROM public.system s JOIN sp_edge e ON e.inner_id = s.id
  -- One pass over the names, since a fleet holds one name at many locations.
  JOIN (SELECT id FROM (SELECT id, count(*) OVER (PARTITION BY location_id, name) AS held
      FROM public.system) h WHERE held > 1) d ON d.id = s.id;
  CREATE UNIQUE INDEX ON sp_name (id);
  CREATE INDEX ON sp_name (depth, name, (coalesce(location_id, '00000000-0000-0000-0000-000000000000')));
  ANALYZE sp_name;
  CREATE INDEX system_name_upgrade_idx
    ON public.system (name, (coalesce(location_id, '00000000-0000-0000-0000-000000000000')));

  -- The outermost first, so an inner system takes the outer one's new name.
  FOR level IN SELECT DISTINCT depth FROM sp_name ORDER BY depth LOOP
    UPDATE sp_name t SET n = r.n, name = pg_temp.system_name_in(r.outer_name, t.stem, r.n)
    FROM (SELECT p.id, o.name AS outer_name, row_number() OVER (
        PARTITION BY p.location_id, pg_temp.system_name_in(o.name, p.stem, 1) ORDER BY p.id) AS n
      FROM sp_name p JOIN public.system o ON o.id = p.outer_id WHERE p.depth = level) r
    WHERE t.id = r.id;

    -- A name another system holds there takes the next number.
    LOOP
      UPDATE sp_name t SET n = t.n + 1, name = pg_temp.system_name_in(o.name, t.stem, t.n + 1)
      FROM public.system o
      WHERE o.id = t.outer_id AND t.depth = level AND (
        EXISTS (SELECT 1 FROM public.system s WHERE s.name = t.name AND s.id <> t.id
          AND coalesce(s.location_id, '00000000-0000-0000-0000-000000000000')
            = coalesce(t.location_id, '00000000-0000-0000-0000-000000000000')
          AND NOT EXISTS (SELECT 1 FROM sp_name q WHERE q.id = s.id AND q.depth = level))
        OR EXISTS (SELECT 1 FROM sp_name q WHERE q.depth = level AND q.name = t.name AND q.id < t.id
          AND coalesce(q.location_id, '00000000-0000-0000-0000-000000000000')
            = coalesce(t.location_id, '00000000-0000-0000-0000-000000000000')));
      EXIT WHEN NOT FOUND;
    END LOOP;

    UPDATE public.system s SET name = t.name, ordinal = CASE WHEN t.name_generated THEN t.n END, updated_at = now()
    FROM sp_name t WHERE s.id = t.id AND t.depth = level;
  END LOOP;
  DROP INDEX public.system_name_upgrade_idx;

  INSERT INTO public.audit_log (verb, resource, resource_id, old, new)
  SELECT 'update', 'system', t.id::text, jsonb_build_object('name', t.was),
    jsonb_build_object('upgrade', 'systems-without-parents', 'what', 'name', 'name', t.name,
      'from', t.outer_id, 'from_name', o.name)
  FROM sp_name t JOIN public.system o ON o.id = t.outer_id;

  CREATE UNIQUE INDEX system_location_name_key ON public.system (location_id, name) WHERE location_id IS NOT NULL;
  CREATE UNIQUE INDEX system_orphan_name_key ON public.system (name) WHERE location_id IS NULL;
END
$upgrade$;

-- migrate:down

-- The column comes back empty: a membership does not say which parent it was.
ALTER TABLE public.system ADD COLUMN IF NOT EXISTS parent_id uuid;
ALTER TABLE public.system DROP CONSTRAINT IF EXISTS system_parent_id_fkey;
ALTER TABLE public.system ADD CONSTRAINT system_parent_id_fkey
  FOREIGN KEY (parent_id) REFERENCES public.system(id) ON DELETE RESTRICT;
CREATE INDEX IF NOT EXISTS system_parent_idx ON public.system (parent_id);
DROP INDEX IF EXISTS public.system_location_name_key;
DROP INDEX IF EXISTS public.system_orphan_name_key;
CREATE UNIQUE INDEX IF NOT EXISTS system_parent_name_key ON public.system (parent_id, name) WHERE parent_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS system_location_name_key ON public.system (location_id, name) WHERE parent_id IS NULL AND location_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS system_orphan_name_key ON public.system (name) WHERE parent_id IS NULL AND location_id IS NULL;

CREATE OR REPLACE FUNCTION public.system_place(of uuid) RETURNS uuid
LANGUAGE sql STABLE AS $f$
  WITH RECURSIVE up(id, parent_id, location_id, n) AS (
    SELECT s.id, s.parent_id, s.location_id, 1 FROM public.system s WHERE s.id = of
    UNION ALL
    SELECT s.id, s.parent_id, s.location_id, up.n + 1 FROM public.system s JOIN up ON s.id = up.parent_id
    WHERE up.location_id IS NULL AND up.n < 64
  )
  SELECT location_id FROM up WHERE location_id IS NOT NULL ORDER BY n LIMIT 1
$f$;

CREATE OR REPLACE FUNCTION public.match_due_system() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  INSERT INTO public.match_due (system_id, component_id)
  WITH RECURSIVE sub(id) AS (
    SELECT NEW.id
    UNION
    SELECT s.id FROM public.system s JOIN sub ON s.parent_id = sub.id
  )
  SELECT id, NULL::uuid FROM sub
  UNION ALL
  SELECT NULL::uuid, m.upstream_component_id FROM public.membership_relationship m JOIN sub ON sub.id = m.downstream_system_id
  WHERE m.upstream_component_id IS NOT NULL;
  RETURN NULL;
END
$f$;

DROP TRIGGER IF EXISTS match_due_system ON public.system;
CREATE TRIGGER match_due_system AFTER UPDATE OF location_id, parent_id ON public.system
  FOR EACH ROW WHEN (OLD.location_id IS DISTINCT FROM NEW.location_id OR OLD.parent_id IS DISTINCT FROM NEW.parent_id)
  EXECUTE FUNCTION public.match_due_system();
