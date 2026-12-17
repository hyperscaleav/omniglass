-- migrate:up

-- The component dependency table retires (#3634, Epic #3624). Every row was
-- moved into the relationship table of its type (20261217165000), with the same
-- id, ends and time made, and the server no longer reads or writes it. Audit
-- rows that name a component_dependency stay as they are.
--
-- A server built between the move and this one could still write the old table.
-- What it wrote is brought over now, just before the drop, by the rules of the
-- first move:
--   a dependency not moved yet is copied the same way;
--   one whose outlet or port changed since moves its relationship to the new one;
--   one removed since (its audit row says so) ends its relationship.
-- Only a dependency that cannot be moved stops this, with nothing changed. The
-- message names the first ones and what to do (the message is all that
-- omniglass migrate prints): remove it or make its relationship by hand, then
-- run omniglass migrate again.
DO $$
DECLARE
    planned bigint;
    moved bigint;
    stuck bigint;
    names text;
BEGIN
    IF to_regclass('public.component_dependency') IS NOT NULL THEN
        LOCK TABLE public.component_dependency IN ACCESS EXCLUSIVE MODE;

        -- How each was made. A dependency has no column for that, but each
        -- write left an audit row in its own transaction, and the latest write
        -- is the one that put it where it is:
        --   proposal  the write was the accept of a proposal, which is decided
        --             at the very time of that audit row
        --   hand      any other write that names a person or their token
        --   seed      a write that names nobody, which only the seed makes
        -- One with no audit row is a proposal's when an accepted proposal has
        -- its exact shape, and otherwise reads as the seed's, the closest
        -- value there is for "nothing says a person made it".
        --
        -- A component runs on one host. One with several keeps the earliest
        -- (two made at the same moment go by id), and the others move as
        -- relationships that end now. So does a row whose place a live
        -- relationship already has, which only happens on a later run.
        CREATE TEMP TABLE moved_dependency ON COMMIT DROP AS
        SELECT d.id, d.type, d.upstream_id, d.instance, d.component_id, d.carries, d.created_at,
            CASE WHEN EXISTS (SELECT 1 FROM public.relationship_proposal p
                    WHERE p.state = 'approved' AND p.downstream_component_id = d.component_id AND p.upstream_component_id = d.upstream_id
                        AND p.relationship_type = d.type AND p.upstream_instance IS NOT DISTINCT FROM d.instance
                        AND (a.ts IS NULL OR p.decided_at = a.ts)) THEN 'proposal'
                WHEN a.by_person THEN 'hand'
                ELSE 'seed' END AS by,
            (d.kind = 'host' AND d.nth > 1) OR EXISTS (SELECT 1 FROM public.relationship r
                WHERE r.relationship_type = d.type AND r.downstream_id = d.component_id
                    AND (d.kind = 'host' OR (r.upstream_id = d.upstream_id AND r.downstream_instance IS NULL
                        AND r.upstream_instance IS NOT DISTINCT FROM d.instance))) AS ends_now
        FROM (
            SELECT *, coalesce(outlet, port) AS instance, signal AS carries,
                CASE kind WHEN 'path' THEN 'connection' ELSE kind END AS type,
                row_number() OVER (PARTITION BY component_id, kind ORDER BY created_at, id) AS nth
            FROM public.component_dependency
        ) d
        LEFT JOIN (
            SELECT DISTINCT ON (resource_id) resource_id, ts,
                (actor_user_id IS NOT NULL OR coalesce(actor_username, '') <> '') AS by_person
            FROM public.audit_log
            WHERE resource = 'component_dependency' AND verb IN ('create', 'update')
            ORDER BY resource_id, seq DESC
        ) a ON a.resource_id = d.id::text
        WHERE NOT EXISTS (SELECT 1 FROM public.relationship_history h WHERE h.relationship_id = d.id);

        INSERT INTO public.power_relationship (id, upstream_component_id, upstream_instance, downstream_component_id, by, created_at, ended_at)
        SELECT id, upstream_id, instance, component_id, by, created_at, CASE WHEN ends_now THEN greatest(now(), created_at) END
        FROM moved_dependency WHERE type = 'power';
        INSERT INTO public.connection_relationship (id, upstream_component_id, upstream_instance, downstream_component_id, by, created_at, ended_at)
        SELECT id, upstream_id, instance, component_id, by, created_at, CASE WHEN ends_now THEN greatest(now(), created_at) END
        FROM moved_dependency WHERE type = 'connection';
        INSERT INTO public.host_relationship (id, upstream_component_id, upstream_instance, downstream_component_id, by, created_at, ended_at)
        SELECT id, upstream_id, instance, component_id, by, created_at, CASE WHEN ends_now THEN greatest(now(), created_at) END
        FROM moved_dependency WHERE type = 'host';
        INSERT INTO public.signal_relationship (id, upstream_component_id, upstream_instance, downstream_component_id, carries, by, created_at, ended_at)
        SELECT id, upstream_id, instance, component_id, carries, by, created_at, CASE WHEN ends_now THEN greatest(now(), created_at) END
        FROM moved_dependency WHERE type = 'signal';

        -- The history trigger wrote a row for each, naming both ends, which is
        -- what a later delete reads their names from. It is dated when the
        -- dependency was made, not when this ran, and one that ends now gets
        -- its second row, dated now.
        UPDATE public.relationship_history h SET at = m.created_at, ended_at = NULL
        FROM moved_dependency m WHERE h.relationship_id = m.id AND h.change = 'created';
        INSERT INTO public.relationship_history (relationship_type, relationship_id, change, at,
            upstream_kind, upstream_id, upstream_name, upstream_instance,
            downstream_kind, downstream_id, downstream_name, downstream_instance, by, ended_at, extra)
        SELECT h.relationship_type, h.relationship_id, 'ended', greatest(now(), m.created_at),
            h.upstream_kind, h.upstream_id, h.upstream_name, h.upstream_instance,
            h.downstream_kind, h.downstream_id, h.downstream_name, h.downstream_instance, h.by, greatest(now(), m.created_at), h.extra
        FROM moved_dependency m
        JOIN public.relationship_history h ON h.relationship_id = m.id AND h.change = 'created'
        WHERE m.ends_now;

        SELECT count(*) INTO planned FROM moved_dependency;
        SELECT count(*) INTO moved FROM moved_dependency m
        JOIN public.relationship_history h ON h.relationship_id = m.id AND h.change = 'created'
            AND h.relationship_type = m.type AND h.at = m.created_at AND h.by = m.by
            AND h.upstream_id = m.upstream_id AND h.upstream_instance IS NOT DISTINCT FROM m.instance AND h.upstream_name <> ''
            AND h.downstream_id = m.component_id AND h.downstream_name <> '';
        IF moved <> planned THEN
            RAISE EXCEPTION 'moved % of % component dependencies into relationships; nothing was changed', moved, planned;
        END IF;
        DROP TABLE moved_dependency;

        -- One whose outlet or port changed since. Its relationship takes the
        -- new one, unless a live relationship already holds that place: that
        -- one stays and is counted below.
        BEGIN
            UPDATE public.power_relationship r SET upstream_instance = d.outlet
            FROM public.component_dependency d
            WHERE r.id = d.id AND d.kind = 'power' AND r.ended_at IS NULL AND r.upstream_instance IS DISTINCT FROM d.outlet;
        EXCEPTION WHEN unique_violation THEN NULL;
        END;
        BEGIN
            UPDATE public.connection_relationship r SET upstream_instance = d.port
            FROM public.component_dependency d
            WHERE r.id = d.id AND d.kind = 'path' AND r.ended_at IS NULL AND r.upstream_instance IS DISTINCT FROM d.port;
        EXCEPTION WHEN unique_violation THEN NULL;
        END;

        -- One removed since: the audit row of its delete names it.
        UPDATE public.power_relationship r SET ended_at = greatest(now(), r.created_at)
        FROM public.audit_log a WHERE a.resource = 'component_dependency' AND a.verb = 'delete' AND a.resource_id = r.id::text AND r.ended_at IS NULL;
        UPDATE public.connection_relationship r SET ended_at = greatest(now(), r.created_at)
        FROM public.audit_log a WHERE a.resource = 'component_dependency' AND a.verb = 'delete' AND a.resource_id = r.id::text AND r.ended_at IS NULL;
        UPDATE public.host_relationship r SET ended_at = greatest(now(), r.created_at)
        FROM public.audit_log a WHERE a.resource = 'component_dependency' AND a.verb = 'delete' AND a.resource_id = r.id::text AND r.ended_at IS NULL;
        UPDATE public.signal_relationship r SET ended_at = greatest(now(), r.created_at)
        FROM public.audit_log a WHERE a.resource = 'component_dependency' AND a.verb = 'delete' AND a.resource_id = r.id::text AND r.ended_at IS NULL;

        -- What is left must match, one dependency for one relationship at the
        -- same outlet or port. A host that was a second one for its component
        -- ended on purpose, and so does not count.
        CREATE TEMP TABLE stuck_dependency ON COMMIT DROP AS
        SELECT d.id, d.kind, c.name AS downstream, u.name AS upstream, coalesce(d.outlet, d.port) AS instance
        FROM public.component_dependency d
        JOIN public.component c ON c.id = d.component_id
        JOIN public.component u ON u.id = d.upstream_id
        WHERE NOT EXISTS (SELECT 1 FROM public.relationship_history h
                WHERE h.relationship_id = d.id AND h.change = 'created')
            OR (NOT EXISTS (SELECT 1 FROM public.relationship rr WHERE rr.id = d.id)
                AND NOT EXISTS (SELECT 1 FROM public.relationship_history h
                    WHERE h.relationship_id = d.id AND h.change = 'ended'))
            OR EXISTS (SELECT 1 FROM public.relationship rr WHERE rr.id = d.id
                AND rr.upstream_instance IS DISTINCT FROM coalesce(d.outlet, d.port));
        SELECT count(*), string_agg(format('%s from %s to %s%s', kind, upstream, downstream, CASE WHEN instance IS NULL THEN '' ELSE ' on ' || instance END), '; ')
        INTO stuck, names FROM (SELECT * FROM stuck_dependency ORDER BY id LIMIT 5) s;
        SELECT count(*) INTO stuck FROM stuck_dependency;
        IF stuck > 0 THEN
            RAISE EXCEPTION '% component dependencies could not be moved into relationships, such as %: remove each one or make its relationship by hand, then run omniglass migrate again; nothing was changed', stuck, names;
        END IF;
        DROP TABLE stuck_dependency;
        DROP TABLE public.component_dependency;
    END IF;
END $$;

ANALYZE public.power_relationship;
ANALYZE public.connection_relationship;
ANALYZE public.host_relationship;
ANALYZE public.signal_relationship;
ANALYZE public.relationship_history;

-- migrate:down

-- The table comes back, filled from the live relationships that fit its shape:
-- a power relationship on an outlet, a connection with or without a port, a
-- host and a signal with no instance, none with one on the downstream. Each
-- keeps its id, ends and time made. Where several join the same two components,
-- the earliest is kept, since the old table held one of a kind. The triggers on
-- it come back with the migration before this one.
CREATE TABLE IF NOT EXISTS public.component_dependency (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    upstream_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    kind text NOT NULL,
    outlet text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    port text,
    signal text,
    CONSTRAINT component_dependency_kind_check CHECK (kind = ANY (ARRAY['power'::text, 'host'::text, 'path'::text, 'signal'::text])),
    CONSTRAINT component_dependency_outlet_check CHECK (
        ((kind = 'power'::text) AND (outlet IS NOT NULL) AND (char_length(outlet) BETWEEN 1 AND 64))
        OR ((kind <> 'power'::text) AND (outlet IS NULL))),
    CONSTRAINT component_dependency_port_check CHECK (
        port IS NULL
        OR ((kind = 'path'::text) AND (char_length(port) BETWEEN 1 AND 64))),
    CONSTRAINT component_dependency_signal_check CHECK (
        (kind = 'signal'::text) = (signal IS NOT NULL)
        AND (signal IS NULL OR signal = ANY (ARRAY['media'::text, 'audio'::text, 'control'::text]))),
    CONSTRAINT component_dependency_self_check CHECK (component_id <> upstream_id),
    CONSTRAINT component_dependency_edge_key UNIQUE (component_id, upstream_id, kind)
);
CREATE INDEX IF NOT EXISTS component_dependency_upstream_idx ON public.component_dependency (upstream_id, kind);

INSERT INTO public.component_dependency (id, component_id, upstream_id, kind, outlet, port, signal, created_at)
SELECT r.id, r.downstream_component_id, r.upstream_component_id, r.kind, r.outlet, r.port, r.signal, r.created_at
FROM (
    SELECT id, downstream_component_id, upstream_component_id, 'power' AS kind, upstream_instance AS outlet, NULL::text AS port, NULL::text AS signal,
        created_at, ended_at, downstream_instance, upstream_instance AS instance FROM public.power_relationship
    UNION ALL SELECT id, downstream_component_id, upstream_component_id, 'path', NULL, upstream_instance, NULL,
        created_at, ended_at, downstream_instance, upstream_instance FROM public.connection_relationship
    UNION ALL SELECT id, downstream_component_id, upstream_component_id, 'host', NULL, NULL, NULL,
        created_at, ended_at, downstream_instance, upstream_instance FROM public.host_relationship WHERE upstream_instance IS NULL
    UNION ALL SELECT id, downstream_component_id, upstream_component_id, 'signal', NULL, NULL, carries,
        created_at, ended_at, downstream_instance, upstream_instance FROM public.signal_relationship WHERE upstream_instance IS NULL
) r
WHERE r.ended_at IS NULL AND r.downstream_instance IS NULL AND char_length(coalesce(r.instance, '')) <= 64
ORDER BY r.created_at, r.id
ON CONFLICT DO NOTHING;
