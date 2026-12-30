-- migrate:up

-- #4167: a connection a switch proposes is an item in Approvals, so its table
-- takes the words a connection has: the two components it joins, from and to,
-- the port it comes from, and a kind from the connection catalog.
--
-- One row for each connection proposed. It is pending until someone decides
-- it, and the source removes a pending one it no longer finds. A rejected one
-- stays, so the same connection is not proposed again. port_neighbors is how
-- many devices the switch itself says are on the port, null when nobody has
-- counted.
CREATE TABLE IF NOT EXISTS public.connection_proposal (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    from_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    from_port text,
    to_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    kind text NOT NULL REFERENCES public.connection_kind(name),
    source text NOT NULL,
    evidence jsonb DEFAULT '[]'::jsonb NOT NULL,
    port_neighbors integer,
    state text DEFAULT 'pending'::text NOT NULL,
    proposed_at timestamp with time zone DEFAULT now() NOT NULL,
    observed_at timestamp with time zone DEFAULT now() NOT NULL,
    decided_at timestamp with time zone,
    decided_by uuid,
    CONSTRAINT connection_proposal_state_check CHECK (state IN ('pending', 'approved', 'rejected')),
    CONSTRAINT connection_proposal_decided_check CHECK ((state = 'pending') = (decided_at IS NULL)),
    CONSTRAINT connection_proposal_not_itself_check CHECK (from_component_id <> to_component_id),
    CONSTRAINT connection_proposal_from_port_check CHECK (char_length(from_port) BETWEEN 1 AND 64),
    CONSTRAINT connection_proposal_source_check CHECK (char_length(source) BETWEEN 1 AND 64),
    CONSTRAINT connection_proposal_port_neighbors_check CHECK (port_neighbors >= 0),
    CONSTRAINT connection_proposal_key UNIQUE NULLS NOT DISTINCT (from_component_id, from_port, to_component_id, kind)
);

-- The other end: what is pending on one component, and a component's delete.
-- The key above serves the switch's end.
CREATE INDEX IF NOT EXISTS connection_proposal_to_idx ON public.connection_proposal (to_component_id);
-- The list reads what is pending, newest first.
CREATE INDEX IF NOT EXISTS connection_proposal_pending_idx ON public.connection_proposal (proposed_at DESC) WHERE state = 'pending';

-- Every proposal moves with its id, its times and what was decided. A proposal
-- of a host link has no kind of connection to be. No source ever wrote one, so
-- there is none to move.
DO $$
BEGIN
    IF to_regclass('public.dependency_proposal') IS NOT NULL THEN
        LOCK TABLE public.dependency_proposal IN ACCESS EXCLUSIVE MODE;
        INSERT INTO public.connection_proposal (id, from_component_id, from_port, to_component_id, kind, source, evidence, state,
            proposed_at, observed_at, decided_at, decided_by)
        SELECT p.id, p.upstream_id, coalesce(nullif(p.outlet, ''), nullif(p.port, '')), p.component_id,
            CASE p.kind WHEN 'power' THEN 'power-cord' ELSE 'network-link' END, p.source, p.evidence,
            CASE p.state WHEN 'open' THEN 'pending' WHEN 'accepted' THEN 'approved' ELSE 'rejected' END,
            p.proposed_at, p.observed_at, p.decided_at, p.decided_by
        FROM public.dependency_proposal p WHERE p.kind IN ('power', 'path')
        ON CONFLICT DO NOTHING;
        DROP TABLE public.dependency_proposal;
    END IF;
END $$;

-- migrate:down

CREATE TABLE IF NOT EXISTS public.dependency_proposal (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    upstream_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    kind text NOT NULL,
    outlet text DEFAULT ''::text NOT NULL,
    port text DEFAULT ''::text NOT NULL,
    source text NOT NULL,
    evidence jsonb DEFAULT '[]'::jsonb NOT NULL,
    state text DEFAULT 'open'::text NOT NULL,
    proposed_at timestamp with time zone DEFAULT now() NOT NULL,
    observed_at timestamp with time zone DEFAULT now() NOT NULL,
    decided_at timestamp with time zone,
    decided_by uuid,
    CONSTRAINT dependency_proposal_kind_check CHECK (kind = ANY (ARRAY['power'::text, 'host'::text, 'path'::text])),
    CONSTRAINT dependency_proposal_state_check CHECK (state = ANY (ARRAY['open'::text, 'accepted'::text, 'dismissed'::text])),
    CONSTRAINT dependency_proposal_decided_check CHECK ((state = 'open'::text) = (decided_at IS NULL)),
    CONSTRAINT dependency_proposal_self_check CHECK (component_id <> upstream_id),
    CONSTRAINT dependency_proposal_edge_check CHECK (
        char_length(outlet) <= 64 AND char_length(port) <= 64
        AND ((kind = 'power'::text) OR (outlet = ''::text))
        AND ((kind = 'path'::text) OR (port = ''::text))),
    CONSTRAINT dependency_proposal_source_check CHECK (char_length(source) BETWEEN 1 AND 64),
    CONSTRAINT dependency_proposal_edge_key UNIQUE (component_id, upstream_id, kind, outlet, port)
);
CREATE INDEX IF NOT EXISTS dependency_proposal_upstream_idx ON public.dependency_proposal (upstream_id, source, state);
CREATE INDEX IF NOT EXISTS dependency_proposal_state_idx ON public.dependency_proposal (state, proposed_at);

INSERT INTO public.dependency_proposal (id, component_id, upstream_id, kind, outlet, port, source, evidence, state, proposed_at, observed_at, decided_at, decided_by)
SELECT p.id, p.to_component_id, p.from_component_id, CASE p.kind WHEN 'power-cord' THEN 'power' ELSE 'path' END,
    CASE WHEN p.kind = 'power-cord' THEN coalesce(p.from_port, '') ELSE '' END,
    CASE WHEN p.kind = 'network-link' THEN coalesce(p.from_port, '') ELSE '' END,
    p.source, p.evidence, CASE p.state WHEN 'pending' THEN 'open' WHEN 'approved' THEN 'accepted' ELSE 'dismissed' END,
    p.proposed_at, p.observed_at, p.decided_at, p.decided_by
FROM public.connection_proposal p WHERE p.kind IN ('power-cord', 'network-link')
ON CONFLICT DO NOTHING;
DROP TABLE IF EXISTS public.connection_proposal;
