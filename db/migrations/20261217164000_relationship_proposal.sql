-- migrate:up

-- A relationship proposal (#3634, Epic #3624): a relationship that discovery
-- found evidence for, held for an operator to accept or dismiss and never
-- applied on its own. It takes the place of dependency_proposal, and holds a
-- proposal of any type whose catalog row allows them. It names the relationship
-- it would make in that relationship's own shape: the type, both ends, both
-- instances (null for none) and the type's own columns (a record's key and
-- value, what a signal carries). source is what proposed it, and evidence the
-- table rows it read.
--
-- There is one row for each proposed relationship: open while its source still
-- finds it, accepted once an operator made it, dismissed once an operator
-- turned it down, which keeps that exact relationship from being proposed
-- again. The same component on another port is a new proposal.
CREATE TABLE IF NOT EXISTS public.relationship_proposal (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    relationship_type text NOT NULL,
    upstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    upstream_instance text,
    downstream_component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    downstream_system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    downstream_instance text,
    key_id uuid REFERENCES public.property_type(id) ON DELETE CASCADE,
    value text,
    carries text,
    source text NOT NULL,
    evidence jsonb DEFAULT '[]'::jsonb NOT NULL,
    state text DEFAULT 'open'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    observed_at timestamp with time zone DEFAULT now() NOT NULL,
    decided_at timestamp with time zone,
    decided_by uuid,
    CONSTRAINT relationship_proposal_type_check CHECK (
        relationship_type IN ('power', 'connection', 'host', 'signal', 'observation', 'management')),
    CONSTRAINT relationship_proposal_downstream_check CHECK (
        (downstream_component_id IS NULL) <> (downstream_system_id IS NULL)
        AND (downstream_system_id IS NULL OR relationship_type = 'observation')),
    CONSTRAINT relationship_proposal_not_itself_check CHECK (
        downstream_component_id IS NULL OR downstream_component_id <> upstream_component_id),
    CONSTRAINT relationship_proposal_instance_check CHECK (
        (upstream_instance IS NULL OR char_length(upstream_instance) BETWEEN 1 AND 256)
        AND (downstream_instance IS NULL OR char_length(downstream_instance) BETWEEN 1 AND 256)),
    -- An observation is on a record, and a management relationship on a record
    -- or a port. A record's key and value go together, and its value is the
    -- instance, as on those types' own tables.
    CONSTRAINT relationship_proposal_record_check CHECK (
        (key_id IS NULL AND value IS NULL AND relationship_type <> 'observation')
        OR (key_id IS NOT NULL AND value IS NOT NULL AND upstream_instance IS NOT DISTINCT FROM value
            AND relationship_type IN ('observation', 'management'))),
    CONSTRAINT relationship_proposal_carries_check CHECK (
        (relationship_type = 'signal') = (carries IS NOT NULL)
        AND (carries IS NULL OR carries IN ('media', 'audio', 'control'))),
    CONSTRAINT relationship_proposal_source_check CHECK (char_length(source) BETWEEN 1 AND 64),
    CONSTRAINT relationship_proposal_state_check CHECK (state IN ('open', 'accepted', 'dismissed')),
    CONSTRAINT relationship_proposal_decided_check CHECK ((state = 'open') = (decided_at IS NULL)),
    -- One row for each proposed relationship, whatever its state.
    CONSTRAINT relationship_proposal_key UNIQUE NULLS NOT DISTINCT (downstream_component_id, downstream_system_id,
        upstream_component_id, relationship_type, upstream_instance, downstream_instance, key_id)
);

-- A source's pass reconciles the open proposals it made on one upstream, the
-- list reads by state, and each end's delete searches its own rows (a
-- component downstream by the key above).
CREATE INDEX IF NOT EXISTS relationship_proposal_upstream_idx ON public.relationship_proposal (upstream_component_id, source, state);
CREATE INDEX IF NOT EXISTS relationship_proposal_downstream_system_idx ON public.relationship_proposal (downstream_system_id)
    WHERE downstream_system_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS relationship_proposal_key_idx ON public.relationship_proposal (key_id) WHERE key_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS relationship_proposal_state_idx ON public.relationship_proposal (state, created_at);

-- migrate:down

DROP TABLE IF EXISTS public.relationship_proposal;
