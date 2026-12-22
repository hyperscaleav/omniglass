-- migrate:up

-- #3636 (phase 4a of #3624, ADR-3624 decisions 2 and 7): a system's members
-- and what fills its slots move into the relationship model.
--
-- A membership says a component or a child system sits in a system. It is
-- the third relationship type, with its own table like manages and
-- schedules. A membership is live while its row exists: removing one deletes
-- the row, and the history trigger keeps it in relationship_history. So
-- ended_at is always empty here, and the readers need no "not ended" test.
CREATE TABLE IF NOT EXISTS public.membership_relationship (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    upstream_component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    upstream_system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    upstream_instance text,
    downstream_system_id uuid NOT NULL REFERENCES public.system(id) ON DELETE CASCADE,
    downstream_instance text,
    is_primary boolean DEFAULT false NOT NULL,
    by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    CONSTRAINT membership_relationship_upstream_check CHECK (num_nonnulls(upstream_component_id, upstream_system_id) = 1),
    CONSTRAINT membership_relationship_not_itself_check CHECK (upstream_system_id IS DISTINCT FROM downstream_system_id),
    CONSTRAINT membership_relationship_upstream_instance_check CHECK (upstream_instance IS NULL),
    CONSTRAINT membership_relationship_downstream_instance_check CHECK (downstream_instance IS NULL),
    -- Only a component has a primary system: the one a question asked
    -- without a system in hand reads.
    CONSTRAINT membership_relationship_primary_check CHECK (NOT is_primary OR upstream_component_id IS NOT NULL),
    CONSTRAINT membership_relationship_by_check CHECK (by IN ('hand', 'proposal', 'match', 'derived', 'seed')),
    CONSTRAINT membership_relationship_ended_check CHECK (ended_at IS NULL)
);

-- One membership per pair, and one primary per component.
CREATE UNIQUE INDEX IF NOT EXISTS membership_relationship_component_key
    ON public.membership_relationship (downstream_system_id, upstream_component_id) WHERE upstream_component_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS membership_relationship_system_key
    ON public.membership_relationship (downstream_system_id, upstream_system_id) WHERE upstream_system_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS membership_relationship_one_primary_key
    ON public.membership_relationship (upstream_component_id) WHERE is_primary;
-- A slot fill names its membership with the system, so it cannot name one
-- of another system's.
CREATE UNIQUE INDEX IF NOT EXISTS membership_relationship_fill_key
    ON public.membership_relationship (id, downstream_system_id);
-- A system's members are read by the system alone, with no test on which
-- kind of member, so the partial keys above cannot serve that read.
CREATE INDEX IF NOT EXISTS membership_relationship_downstream_system_idx
    ON public.membership_relationship (downstream_system_id);
CREATE INDEX IF NOT EXISTS membership_relationship_upstream_component_idx
    ON public.membership_relationship (upstream_component_id) WHERE upstream_component_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS membership_relationship_upstream_system_idx
    ON public.membership_relationship (upstream_system_id) WHERE upstream_system_id IS NOT NULL;

CREATE OR REPLACE FUNCTION public.membership_relationship_history() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    r public.membership_relationship;
    last public.relationship_history;
    up_kind text;
    up_id uuid;
    up_name text;
    down_name text;
    change text;
BEGIN
    IF TG_OP = 'DELETE' THEN
        r := OLD;
        change := 'deleted';
        SELECT * INTO last FROM public.relationship_history h
            WHERE h.relationship_id = r.id ORDER BY h.id DESC LIMIT 1;
        up_name := last.upstream_name;
        down_name := last.downstream_name;
    ELSE
        r := NEW;
        IF TG_OP = 'INSERT' THEN
            change := 'created';
        ELSE
            change := 'updated';
        END IF;
        IF r.upstream_component_id IS NOT NULL THEN
            SELECT name INTO up_name FROM public.component WHERE id = r.upstream_component_id;
        ELSE
            SELECT name INTO up_name FROM public.system WHERE id = r.upstream_system_id;
        END IF;
        SELECT name INTO down_name FROM public.system WHERE id = r.downstream_system_id;
    END IF;
    IF r.upstream_component_id IS NOT NULL THEN
        up_kind := 'component';
        up_id := r.upstream_component_id;
    ELSE
        up_kind := 'system';
        up_id := r.upstream_system_id;
    END IF;
    INSERT INTO public.relationship_history (relationship_type, relationship_id, change,
        upstream_kind, upstream_id, upstream_name, upstream_instance,
        downstream_kind, downstream_id, downstream_name, downstream_instance, by, ended_at, extra)
    VALUES ('membership', r.id, change,
        up_kind, up_id, coalesce(up_name, ''), r.upstream_instance,
        'system', r.downstream_system_id, coalesce(down_name, ''), r.downstream_instance,
        r."by", r.ended_at, jsonb_build_object('is_primary', r.is_primary));
    RETURN NULL;
END
$$;

DROP TRIGGER IF EXISTS membership_relationship_history ON public.membership_relationship;
CREATE TRIGGER membership_relationship_history
    AFTER INSERT OR UPDATE OR DELETE ON public.membership_relationship
    FOR EACH ROW EXECUTE FUNCTION public.membership_relationship_history();

-- A slot fill puts one filler in one position of a system's slot. The filler
-- is a membership (a component or a system); a service's record filling a
-- serves slot comes with #3756. Each names the system with it, so a fill
-- always hangs on a relationship to its own system. A filler fills one slot
-- per system. The relationship cannot go while a fill hangs on it (the
-- foreign keys are NO ACTION), so the delete of a component or a system in a
-- slot ends its fills first, audited, in the same transaction. A system's
-- delete takes its own fills and memberships in the same statement.
CREATE TABLE IF NOT EXISTS public.slot_fill (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    system_id uuid NOT NULL REFERENCES public.system(id) ON DELETE CASCADE,
    slot_id uuid NOT NULL REFERENCES public.system_slot(id) ON DELETE CASCADE,
    "position" integer NOT NULL,
    route_instance text,
    membership_relationship_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT slot_fill_position_check CHECK ("position" >= 1),
    CONSTRAINT slot_fill_membership_fkey FOREIGN KEY (membership_relationship_id, system_id)
        REFERENCES public.membership_relationship (id, downstream_system_id),
    -- Two fills trade places in one statement (:swapPositions), so the
    -- position key is checked at the end of the transaction when asked.
    CONSTRAINT slot_fill_position_key UNIQUE (system_id, slot_id, "position") DEFERRABLE INITIALLY IMMEDIATE
);
CREATE UNIQUE INDEX IF NOT EXISTS slot_fill_membership_key
    ON public.slot_fill (membership_relationship_id) WHERE membership_relationship_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS slot_fill_slot_idx ON public.slot_fill (slot_id);

-- The backfill (forward only, and a second run changes nothing). Each system
-- member becomes one membership with its id, ends, default and creation
-- time. A member row's updated_at (when its default last moved) is not
-- carried: the audit trail keeps each move, and relationship_history keeps
-- each one from now on.
DO $$ BEGIN
  IF to_regclass('public.system_member') IS NOT NULL THEN
    INSERT INTO public.membership_relationship (id, upstream_component_id, downstream_system_id, is_primary, by, created_at)
    SELECT m.id, m.component_id, m.system_id, m.is_primary, 'hand', m.created_at
    FROM public.system_member m
    ON CONFLICT DO NOTHING;
  END IF;
END $$;

-- A child system in a slot had no member row: it becomes a member of the
-- system whose slot it fills, made when it was put there. Then every
-- assignment becomes one fill with its id, slot, position, route and
-- creation time, on the membership of its component or child system.
DO $$ BEGIN
  IF to_regclass('public.system_slot_assignment') IS NOT NULL THEN
    INSERT INTO public.membership_relationship (upstream_system_id, downstream_system_id, by, created_at)
    SELECT a.child_system_id, a.system_id, 'hand', a.created_at
    FROM public.system_slot_assignment a
    WHERE a.child_system_id IS NOT NULL
    ON CONFLICT DO NOTHING;
    -- A component in a slot was always made a member first, so this finds
    -- none on a database the server wrote. One written another way still
    -- keeps its fill: the component becomes a member, not its default.
    INSERT INTO public.membership_relationship (upstream_component_id, downstream_system_id, by, created_at)
    SELECT DISTINCT ON (a.system_id, a.component_id) a.component_id, a.system_id, 'hand', a.created_at
    FROM public.system_slot_assignment a
    WHERE a.component_id IS NOT NULL
    ORDER BY a.system_id, a.component_id, a.created_at
    ON CONFLICT DO NOTHING;
    INSERT INTO public.slot_fill (id, system_id, slot_id, "position", route_instance, membership_relationship_id, created_at)
    SELECT a.id, a.system_id, a.slot_id, a."position", a.route_instance, m.id, a.created_at
    FROM public.system_slot_assignment a
    JOIN public.membership_relationship m ON m.downstream_system_id = a.system_id
     AND (m.upstream_component_id = a.component_id OR m.upstream_system_id = a.child_system_id)
    -- Not ON CONFLICT: the position key is deferrable, which it cannot arbitrate.
    WHERE NOT EXISTS (SELECT 1 FROM public.slot_fill f WHERE f.id = a.id);
  END IF;
END $$;

-- Where a component is, and what the matching pass looks at again when a
-- component joins or leaves a system or a system moves (#3760), read
-- membership now. Only a component's membership moves a match: a child
-- system's place is its own.
CREATE OR REPLACE FUNCTION public.component_place(of uuid) RETURNS uuid
LANGUAGE sql STABLE AS $f$
  SELECT coalesce(public.component_chain_place(of),
    (SELECT public.system_place(m.downstream_system_id) FROM public.membership_relationship m
     WHERE m.upstream_component_id = of AND m.is_primary LIMIT 1))
$f$;

CREATE OR REPLACE FUNCTION public.match_due_membership() RETURNS trigger
LANGUAGE plpgsql AS $f$
BEGIN
  IF TG_OP <> 'INSERT' AND OLD.upstream_component_id IS NOT NULL THEN
    INSERT INTO public.match_due (component_id, system_id) VALUES (OLD.upstream_component_id, NULL), (NULL, OLD.downstream_system_id);
  END IF;
  IF TG_OP <> 'DELETE' AND NEW.upstream_component_id IS NOT NULL THEN
    INSERT INTO public.match_due (component_id, system_id) VALUES (NEW.upstream_component_id, NULL), (NULL, NEW.downstream_system_id);
  END IF;
  RETURN NULL;
END
$f$;
-- Made after the backfill, so moving the rows marks nothing: nothing moved.
DROP TRIGGER IF EXISTS match_due_membership ON public.membership_relationship;
CREATE TRIGGER match_due_membership AFTER INSERT OR UPDATE OR DELETE ON public.membership_relationship
  FOR EACH ROW EXECUTE FUNCTION public.match_due_membership();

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

-- The relationship view with membership in it: every type's live rows as one
-- list, as the catalog implies (TestTheRelationshipViewMatchesTheCatalog). It
-- gains a column, is_primary, so it is dropped and made again.
DROP VIEW IF EXISTS public.relationship;
CREATE VIEW public.relationship AS
SELECT 'manages'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    CASE WHEN r.downstream_component_id IS NOT NULL THEN 'component'::text ELSE 'system'::text END AS downstream_kind,
    COALESCE(r.downstream_component_id, r.downstream_system_id) AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    NULL::boolean AS is_primary,
    r.key_id,
    r.value
  FROM public.manages_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'membership'::text AS relationship_type,
    r.id,
    CASE WHEN r.upstream_component_id IS NOT NULL THEN 'component'::text ELSE 'system'::text END AS upstream_kind,
    COALESCE(r.upstream_component_id, r.upstream_system_id) AS upstream_id,
    r.upstream_instance,
    'system'::text AS downstream_kind,
    r.downstream_system_id AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    r.is_primary,
    NULL::uuid AS key_id,
    NULL::text AS value
  FROM public.membership_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'schedules'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    'system'::text AS downstream_kind,
    r.downstream_system_id AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    NULL::boolean AS is_primary,
    r.key_id,
    r.value
  FROM public.schedules_relationship r
  WHERE r.ended_at IS NULL;

-- migrate:down


DROP VIEW IF EXISTS public.relationship;
CREATE VIEW public.relationship AS
SELECT 'manages'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    CASE WHEN r.downstream_component_id IS NOT NULL THEN 'component'::text ELSE 'system'::text END AS downstream_kind,
    COALESCE(r.downstream_component_id, r.downstream_system_id) AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    r.key_id,
    r.value
  FROM public.manages_relationship r
  WHERE r.ended_at IS NULL
UNION ALL
SELECT 'schedules'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    'system'::text AS downstream_kind,
    r.downstream_system_id AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    r.key_id,
    r.value
  FROM public.schedules_relationship r
  WHERE r.ended_at IS NULL;

CREATE OR REPLACE FUNCTION public.component_place(of uuid) RETURNS uuid
LANGUAGE sql STABLE AS $f$
  SELECT coalesce(public.component_chain_place(of),
    (SELECT public.system_place(m.system_id) FROM public.system_member m WHERE m.component_id = of AND m.is_primary LIMIT 1))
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
  SELECT NULL::uuid, m.component_id FROM public.system_member m JOIN sub ON sub.id = m.system_id;
  RETURN NULL;
END
$f$;

DROP TRIGGER IF EXISTS match_due_member ON public.system_member;
CREATE TRIGGER match_due_member AFTER INSERT OR UPDATE OR DELETE ON public.system_member
  FOR EACH ROW EXECUTE FUNCTION public.match_due_member();
DROP TRIGGER IF EXISTS match_due_membership ON public.membership_relationship;
DROP FUNCTION IF EXISTS public.match_due_membership();

DROP TABLE IF EXISTS public.slot_fill;
DROP TRIGGER IF EXISTS membership_relationship_history ON public.membership_relationship;
DROP FUNCTION IF EXISTS public.membership_relationship_history();
DELETE FROM public.relationship_history WHERE relationship_type = 'membership';
DROP TABLE IF EXISTS public.membership_relationship;
