-- migrate:up

-- #2875: a switch port is a path dependency. A path edge (reached through the
-- upstream) may name the port of the upstream it hangs off, as a power edge
-- names the outlet that feeds it: a port going down explains what is plugged
-- into it. The port is optional on a path edge (a gateway names none) and
-- refused on every other kind.
ALTER TABLE public.component_dependency
    ADD COLUMN IF NOT EXISTS port text;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'component_dependency_port_check') THEN
        ALTER TABLE public.component_dependency ADD CONSTRAINT component_dependency_port_check CHECK (
            port IS NULL
            OR ((kind = 'path'::text) AND (char_length(port) BETWEEN 1 AND 64)));
    END IF;
END $$;

-- A dependency proposal (#2875, ADR-2875): an edge a discovery source found
-- evidence for (a switch's LLDP neighbor and forwarding tables, for a port),
-- held for an operator to accept or dismiss and never applied on its own. It
-- names the edge it would record in the edge's own shape (the dependent, the
-- upstream, the kind and its outlet or port, '' for none), the source that
-- proposed it and the evidence, the table rows it read. One row per proposed
-- edge: open while the source still finds it, accepted once an operator made
-- it the declared edge, dismissed once an operator turned it down, which keeps
-- the same edge from being proposed again. A source that stops finding an open
-- proposal removes it; an edge it finds anew in a different shape (another
-- port) is a new proposal, never a rewrite of the declared edge.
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

-- A source's pass reconciles the open proposals it made on one upstream; the
-- list reads by state; the dependent end rides the unique key.
CREATE INDEX IF NOT EXISTS dependency_proposal_upstream_idx ON public.dependency_proposal (upstream_id, source, state);
CREATE INDEX IF NOT EXISTS dependency_proposal_state_idx ON public.dependency_proposal (state, proposed_at);

-- migrate:down

DROP TABLE IF EXISTS public.dependency_proposal;
ALTER TABLE public.component_dependency DROP CONSTRAINT IF EXISTS component_dependency_port_check;
ALTER TABLE public.component_dependency DROP COLUMN IF EXISTS port;
