-- migrate:up

-- The component dependency table retires (#3634, Epic #3624). Every row was
-- moved into the relationship table of its type (20261217165000), with the same
-- id, ends and time made, and the server no longer reads or writes it. Audit
-- rows that name a component_dependency stay as they are.
--
-- A server built between the move and this one could still write the old table.
-- What it wrote is not in the relationships, so it is not dropped unseen: a row
-- with no relationship, one whose outlet or port has changed since, or a
-- relationship whose dependency was removed since, stops this with nothing
-- changed.
DO $$
DECLARE
    left_behind bigint;
BEGIN
    IF to_regclass('public.component_dependency') IS NOT NULL THEN
        LOCK TABLE public.component_dependency IN ACCESS EXCLUSIVE MODE;
        SELECT (SELECT count(*) FROM public.component_dependency d
                WHERE NOT EXISTS (SELECT 1 FROM public.relationship_history h
                    WHERE h.relationship_id = d.id AND h.change = 'created'
                        AND h.upstream_instance IS NOT DISTINCT FROM coalesce(d.outlet, d.port)))
            -- The relationship list holds live ones only.
            + (SELECT count(*) FROM public.relationship r
                JOIN public.audit_log a ON a.resource = 'component_dependency' AND a.verb = 'delete' AND a.resource_id = r.id::text
                WHERE r.relationship_type IN ('power', 'connection', 'host', 'signal'))
        INTO left_behind;
        IF left_behind > 0 THEN
            RAISE EXCEPTION '% component dependencies were written after they became relationships; nothing was changed', left_behind
                USING HINT = 'Roll back below 20261217165000 and migrate again: that moves every dependency as it is now.';
        END IF;
        DROP TABLE public.component_dependency;
    END IF;
END $$;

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
