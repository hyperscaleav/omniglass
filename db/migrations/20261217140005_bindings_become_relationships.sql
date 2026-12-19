-- migrate:up

-- Identity bindings become relationships (#3633, Epic #3624): a booking
-- service's binding of a room becomes a schedules row, and every other binding
-- a manages row. The inbox of unbound identities becomes the unmatched
-- records. Both old
-- tables are dropped in the same transaction that moves their rows, after the
-- counts are checked, so a failure leaves the old tables as they were. A
-- database where the old tables are already gone is left alone, so the file is
-- safe to run twice.

-- A record a managing component reported that no relationship names: one row
-- per component, key and value, with how often and when it was heard and the types
-- its samples carried. Nothing about the value lands on any system or
-- component. Bounded per service and aged out by the writer.
CREATE TABLE IF NOT EXISTS public.unmatched_record (
    upstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    key_id uuid NOT NULL REFERENCES public.property_type(id) ON DELETE CASCADE,
    value text NOT NULL,
    heard_count bigint NOT NULL,
    first_heard_at timestamp with time zone NOT NULL,
    last_heard_at timestamp with time zone NOT NULL,
    carried_type_ids uuid[] NOT NULL DEFAULT '{}',
    PRIMARY KEY (upstream_component_id, key_id, value)
);
CREATE INDEX IF NOT EXISTS unmatched_record_heard_idx ON public.unmatched_record (upstream_component_id, last_heard_at DESC);

-- Deleting a component removes every relationship it is the upstream of, the
-- ended ones too, and the live record index covers only the live ones.
CREATE INDEX IF NOT EXISTS manages_relationship_upstream_component_idx ON public.manages_relationship (upstream_component_id);

DO $$
DECLARE
    bindings bigint;
    moved bigint;
    unbound bigint;
    unmatched bigint;
BEGIN
    IF to_regclass('public.identity_binding') IS NOT NULL THEN
        LOCK TABLE public.identity_binding IN ACCESS EXCLUSIVE MODE;
        LOCK TABLE public.manages_relationship IN SHARE ROW EXCLUSIVE MODE;
        LOCK TABLE public.schedules_relationship IN SHARE ROW EXCLUSIVE MODE;

        -- Every binding, with how it was made. A binding has no column for
        -- that, but each write left an audit row in its own transaction: one
        -- naming a person (or their token) means it was made by hand, one
        -- naming nobody was the seed's. The latest write is the one that put
        -- the binding where it is. A relationship that already routes the same
        -- record keeps routing it; the binding then moves as an ended
        -- relationship, so it is still on record.
        --
        -- A booking service's binding of a room becomes a schedules row. A
        -- booking service is known by the key its records carry: sched-room-id,
        -- the id a room-booking platform gives a room (a builtin key), or the
        -- lab booking service's booking-room-id. No other service reports
        -- either. A binding of one of those to a component, which a booking
        -- service has no use for, stays a manages row, since a schedules row
        -- reaches only a system.
        CREATE TEMP TABLE moved_binding ON COMMIT DROP AS
        SELECT b.id, b.upstream_component_id, b.property_type_id, b.value, b.component_id, b.system_id, b.created_at,
            CASE WHEN a.by_person THEN 'hand' ELSE 'seed' END AS by,
            (b.system_id IS NOT NULL AND pt.name IN ('sched-room-id', 'booking-room-id')) AS schedules,
            EXISTS (SELECT 1 FROM public.manages_relationship r
                WHERE r.upstream_component_id = b.upstream_component_id AND r.key_id = b.property_type_id
                    AND r.value = b.value AND r.ended_at IS NULL)
            OR EXISTS (SELECT 1 FROM public.schedules_relationship r
                WHERE r.upstream_component_id = b.upstream_component_id AND r.key_id = b.property_type_id
                    AND r.value = b.value AND r.ended_at IS NULL) AS already_routed
        FROM public.identity_binding b
        JOIN public.property_type pt ON pt.id = b.property_type_id
        LEFT JOIN (
            SELECT DISTINCT ON (resource_id) resource_id,
                (actor_user_id IS NOT NULL OR coalesce(actor_username, '') <> '') AS by_person
            FROM public.audit_log
            WHERE resource = 'identity_binding' AND verb IN ('create', 'update')
            ORDER BY resource_id, seq DESC
        ) a ON a.resource_id = b.id::text;

        -- The relationship keeps the binding's id: both are uuidv7, and the
        -- audit rows that name the binding then still name the relationship
        -- it became.
        INSERT INTO public.manages_relationship (id, upstream_component_id, upstream_instance,
            downstream_component_id, downstream_system_id, key_id, value, by, created_at, ended_at)
        SELECT id, upstream_component_id, value, component_id, system_id, property_type_id, value, by, created_at,
            CASE WHEN already_routed THEN greatest(now(), created_at) END
        FROM moved_binding WHERE NOT schedules;
        INSERT INTO public.schedules_relationship (id, upstream_component_id, upstream_instance,
            downstream_system_id, key_id, value, by, created_at, ended_at)
        SELECT id, upstream_component_id, value, system_id, property_type_id, value, by, created_at,
            CASE WHEN already_routed THEN greatest(now(), created_at) END
        FROM moved_binding WHERE schedules;

        -- A binding kept no time of its own for when its service last reported
        -- the record, and a command through a manager is refused for a record
        -- never reported. So each moved record takes the time of the newest
        -- value its service landed on the same owner (the tables hold it for
        -- values that changed, which is a time the service certainly reported
        -- at or after). A record the service landed nothing for stays never
        -- reported until it reports again.
        -- Each newest time is worked out once for the whole set, in one pass
        -- over the values, and then joined to the bindings: a read per
        -- binding would read the whole history once for each.
        INSERT INTO public.manages_relationship_live (relationship_id, last_reported_at)
        SELECT m.id, l.at
        FROM (SELECT * FROM moved_binding WHERE NOT schedules) m
        JOIN (
            SELECT p.upstream_component_id, coalesce(p.component_id, p.system_id) AS owner_id, max(p.ts) AS at
            FROM public.property p
            WHERE p.provenance = 'observed' AND p.upstream_component_id IN (SELECT upstream_component_id FROM moved_binding)
                AND coalesce(p.component_id, p.system_id) IS NOT NULL
            GROUP BY 1, 2
        ) l ON l.upstream_component_id = m.upstream_component_id AND l.owner_id = coalesce(m.component_id, m.system_id)
        WHERE l.at <= now()
        ON CONFLICT (relationship_id) DO NOTHING;
        -- The same for the newest sample of each metric series the service
        -- landed on the owner, taking the later of the two times. A database
        -- with no metric series table has none to read.
        IF to_regclass('public.metric_series') IS NOT NULL THEN
            EXECUTE $q$
                INSERT INTO public.manages_relationship_live (relationship_id, last_reported_at)
                SELECT m.id, l.at
                FROM (SELECT * FROM moved_binding WHERE NOT schedules) m
                JOIN (
                    SELECT s.upstream_component_id, coalesce(s.component_id, s.system_id) AS owner_id, max(x.ts) AS at
                    FROM public.metric_series s
                    CROSS JOIN LATERAL (SELECT ts FROM public.metric WHERE series_id = s.id ORDER BY ts DESC, id DESC LIMIT 1) x
                    WHERE s.provenance = 'observed' AND s.upstream_component_id IN (SELECT upstream_component_id FROM moved_binding)
                        AND coalesce(s.component_id, s.system_id) IS NOT NULL
                    GROUP BY 1, 2
                ) l ON l.upstream_component_id = m.upstream_component_id AND l.owner_id = coalesce(m.component_id, m.system_id)
                WHERE l.at <= now()
                ON CONFLICT (relationship_id) DO UPDATE
                    SET last_reported_at = greatest(manages_relationship_live.last_reported_at, excluded.last_reported_at)
            $q$;
        END IF;

        -- The history trigger wrote a row for each, naming both ends. It is
        -- dated when the binding was made, not when this ran, and an ended
        -- one gets its second row, dated now.
        UPDATE public.relationship_history h SET at = m.created_at, ended_at = NULL
        FROM moved_binding m WHERE h.relationship_id = m.id AND h.change = 'created';
        INSERT INTO public.relationship_history (relationship_type, relationship_id, change, at,
            upstream_kind, upstream_id, upstream_name, upstream_instance,
            downstream_kind, downstream_id, downstream_name, downstream_instance, by, ended_at, extra)
        SELECT h.relationship_type, h.relationship_id, 'ended', r.ended_at,
            h.upstream_kind, h.upstream_id, h.upstream_name, h.upstream_instance,
            h.downstream_kind, h.downstream_id, h.downstream_name, h.downstream_instance, h.by, r.ended_at, h.extra
        FROM moved_binding m
        JOIN (SELECT id, ended_at FROM public.manages_relationship
            UNION ALL SELECT id, ended_at FROM public.schedules_relationship) r ON r.id = m.id
        JOIN public.relationship_history h ON h.relationship_id = m.id AND h.change = 'created'
        WHERE m.already_routed;

        SELECT count(*) INTO bindings FROM public.identity_binding;
        -- Each binding is in exactly one of the two tables, with its ends, its
        -- record and its creation time.
        SELECT count(*) INTO moved FROM public.identity_binding b
        JOIN (SELECT id, upstream_component_id, key_id, value, downstream_component_id, downstream_system_id, created_at
                FROM public.manages_relationship
            UNION ALL SELECT id, upstream_component_id, key_id, value, NULL::uuid, downstream_system_id, created_at
                FROM public.schedules_relationship) r ON r.id = b.id
            AND r.upstream_component_id = b.upstream_component_id AND r.key_id = b.property_type_id AND r.value = b.value
            AND r.downstream_component_id IS NOT DISTINCT FROM b.component_id
            AND r.downstream_system_id IS NOT DISTINCT FROM b.system_id
            AND r.created_at = b.created_at
        WHERE EXISTS (SELECT 1 FROM public.relationship_history h WHERE h.relationship_id = b.id);
        IF moved <> bindings THEN
            RAISE EXCEPTION 'moved % of % identity bindings into manages and schedules relationships; nothing was changed', moved, bindings;
        END IF;
        DROP TABLE moved_binding;
        DROP TABLE public.identity_binding;
    END IF;

    IF to_regclass('public.unbound_identity') IS NOT NULL THEN
        LOCK TABLE public.unbound_identity IN ACCESS EXCLUSIVE MODE;
        INSERT INTO public.unmatched_record (upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at, carried_type_ids)
        SELECT upstream_component_id, property_type_id, value, heard_count, first_heard_at, last_heard_at, carried_type_ids
        FROM public.unbound_identity;
        GET DIAGNOSTICS unmatched = ROW_COUNT;
        SELECT count(*) INTO unbound FROM public.unbound_identity;
        IF unmatched <> unbound THEN
            RAISE EXCEPTION 'moved % of % unbound identities into unmatched records; nothing was changed', unmatched, unbound;
        END IF;
        DROP TABLE public.unbound_identity;
    END IF;
END $$;

-- migrate:down

DROP INDEX IF EXISTS public.manages_relationship_upstream_component_idx;

CREATE TABLE IF NOT EXISTS public.identity_binding (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    upstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    property_type_id uuid NOT NULL REFERENCES public.property_type(id) ON DELETE RESTRICT,
    value text NOT NULL,
    owner_kind text NOT NULL,
    component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT identity_binding_value_check CHECK (char_length(value) BETWEEN 1 AND 256),
    CONSTRAINT identity_binding_owner_kind_check CHECK (owner_kind = ANY (ARRAY['component'::text, 'system'::text])),
    CONSTRAINT identity_binding_owner_arc CHECK (
        ((owner_kind = 'component'::text) AND (component_id IS NOT NULL) AND (system_id IS NULL))
        OR ((owner_kind = 'system'::text) AND (system_id IS NOT NULL) AND (component_id IS NULL))),
    CONSTRAINT identity_binding_identity_key UNIQUE (upstream_component_id, property_type_id, value)
);
CREATE INDEX IF NOT EXISTS identity_binding_component_idx ON public.identity_binding (component_id)
    WHERE component_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS identity_binding_system_idx ON public.identity_binding (system_id)
    WHERE system_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS identity_binding_property_type_idx ON public.identity_binding (property_type_id);

CREATE TABLE IF NOT EXISTS public.unbound_identity (
    upstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    property_type_id uuid NOT NULL REFERENCES public.property_type(id) ON DELETE CASCADE,
    value text NOT NULL,
    heard_count bigint NOT NULL,
    first_heard_at timestamp with time zone NOT NULL,
    last_heard_at timestamp with time zone NOT NULL,
    carried_type_ids uuid[] NOT NULL DEFAULT '{}',
    PRIMARY KEY (upstream_component_id, property_type_id, value)
);
CREATE INDEX IF NOT EXISTS unbound_identity_heard_idx ON public.unbound_identity (upstream_component_id, last_heard_at DESC);

-- A live relationship goes back to a binding when it was one (an audit row
-- still names it as an identity binding) or when it ends on a component, which
-- the older server makes no other way. The rest stay: the older server routes
-- by both stores. An ended one stays too, since a binding cannot be ended.
CREATE TEMP TABLE moved_back ON COMMIT DROP AS
SELECT r.* FROM public.manages_relationship r
WHERE r.ended_at IS NULL AND (r.downstream_component_id IS NOT NULL
    OR r.id::text IN (SELECT resource_id FROM public.audit_log WHERE resource = 'identity_binding'));
INSERT INTO public.identity_binding (id, upstream_component_id, property_type_id, value, owner_kind, component_id, system_id, created_at)
SELECT id, upstream_component_id, key_id, value,
    CASE WHEN downstream_system_id IS NOT NULL THEN 'system' ELSE 'component' END,
    downstream_component_id, downstream_system_id, created_at
FROM moved_back;
DELETE FROM public.manages_relationship WHERE id IN (SELECT id FROM moved_back);
DELETE FROM public.relationship_history WHERE relationship_id IN (SELECT id FROM moved_back);
DROP TABLE moved_back;

-- Every live schedules row goes back to a binding: the older server reads no
-- schedules table.
INSERT INTO public.identity_binding (id, upstream_component_id, property_type_id, value, owner_kind, component_id, system_id, created_at)
SELECT id, upstream_component_id, key_id, value, 'system', NULL, downstream_system_id, created_at
FROM public.schedules_relationship WHERE ended_at IS NULL;
DELETE FROM public.relationship_history WHERE relationship_id IN (SELECT id FROM public.schedules_relationship);
DELETE FROM public.schedules_relationship;

INSERT INTO public.unbound_identity (upstream_component_id, property_type_id, value, heard_count, first_heard_at, last_heard_at, carried_type_ids)
SELECT upstream_component_id, key_id, value, heard_count, first_heard_at, last_heard_at, carried_type_ids
FROM public.unmatched_record;
DROP TABLE IF EXISTS public.unmatched_record;
