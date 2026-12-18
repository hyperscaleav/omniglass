-- migrate:up

-- The dependency proposal table retires (#3754, Epic #3624). Every row was
-- moved into relationship_proposal by the migration before it, with the same
-- id, ends and time proposed, and the server no longer reads or writes it.
-- The inbox reads relationship_proposal.
--
-- A server built before the inbox could still write the old table after that
-- copy: a new proposal, or a decision on one already copied. They are brought
-- over now, just before the drop. A proposal not here yet is copied as the
-- first move did. A decision comes over only for a proposal that still waits
-- here, so one made in the inbox since is never undone.
DO $$
BEGIN
    IF to_regclass('public.dependency_proposal') IS NOT NULL THEN
        LOCK TABLE public.dependency_proposal IN ACCESS EXCLUSIVE MODE;
        INSERT INTO public.relationship_proposal (id, relationship_type, upstream_component_id, upstream_instance, downstream_component_id,
            source, evidence, state, proposed_at, observed_at, decided_at, decided_by)
        SELECT id, CASE kind WHEN 'path' THEN 'connection' ELSE kind END, upstream_id, coalesce(nullif(outlet, ''), nullif(port, '')), component_id,
            source, evidence, CASE state WHEN 'open' THEN 'waiting' WHEN 'accepted' THEN 'approved' ELSE 'rejected' END,
            proposed_at, observed_at, decided_at, decided_by
        FROM public.dependency_proposal
        ON CONFLICT DO NOTHING;
        UPDATE public.relationship_proposal r
        SET state = CASE p.state WHEN 'accepted' THEN 'approved' ELSE 'rejected' END, decided_at = p.decided_at, decided_by = p.decided_by
        FROM public.dependency_proposal p
        WHERE r.id = p.id AND r.state = 'waiting' AND p.state <> 'open';
    END IF;
END $$;
DROP TABLE IF EXISTS public.dependency_proposal;
ANALYZE public.relationship_proposal;

-- migrate:down

-- The table comes back, filled from the proposals that fit its shape: a power,
-- host or connection between two components, with no key, signal or row on the
-- downstream, and a row on the upstream only for a power outlet or a connection
-- port. Each keeps its id, ends and time proposed. A proposal of any other
-- shape has no old row to go back to.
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

INSERT INTO public.dependency_proposal (id, component_id, upstream_id, kind, outlet, port, source, evidence, state,
    proposed_at, observed_at, decided_at, decided_by)
SELECT p.id, p.downstream_component_id, p.upstream_component_id, CASE p.relationship_type WHEN 'connection' THEN 'path' ELSE p.relationship_type END,
    CASE WHEN p.relationship_type = 'power' THEN coalesce(p.upstream_instance, '') ELSE '' END,
    CASE WHEN p.relationship_type = 'connection' THEN coalesce(p.upstream_instance, '') ELSE '' END,
    p.source, p.evidence, CASE p.state WHEN 'waiting' THEN 'open' WHEN 'approved' THEN 'accepted' ELSE 'dismissed' END,
    p.proposed_at, p.observed_at, p.decided_at, p.decided_by
FROM public.relationship_proposal p
WHERE p.relationship_type IN ('power', 'host', 'connection') AND p.downstream_component_id IS NOT NULL
    AND p.key_id IS NULL AND p.carries IS NULL AND p.downstream_instance IS NULL
    AND (p.upstream_instance IS NULL OR p.relationship_type IN ('power', 'connection'))
    AND char_length(coalesce(p.upstream_instance, '')) <= 64
ON CONFLICT DO NOTHING;
