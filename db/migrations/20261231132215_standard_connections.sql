-- migrate:up

-- The connections a standard declares (#3809): a cable or a link from a
-- position in one of its slots to a position in another. Every system built
-- from the standard gets the connection when both positions are filled. A port
-- is null while the standard does not say which one.
CREATE TABLE IF NOT EXISTS public.standard_connection (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    standard_id uuid NOT NULL REFERENCES public.standard(id) ON DELETE CASCADE,
    kind text NOT NULL REFERENCES public.connection_kind(name),
    from_slot_id uuid NOT NULL REFERENCES public.system_slot(id) ON DELETE CASCADE,
    from_position integer DEFAULT 1 NOT NULL,
    from_port text,
    to_slot_id uuid NOT NULL REFERENCES public.system_slot(id) ON DELETE CASCADE,
    to_position integer DEFAULT 1 NOT NULL,
    to_port text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT standard_connection_position_check CHECK (from_position >= 1 AND to_position >= 1),
    CONSTRAINT standard_connection_not_itself_check CHECK (from_slot_id <> to_slot_id OR from_position <> to_position),
    CONSTRAINT standard_connection_from_port_check CHECK (char_length(from_port) BETWEEN 1 AND 64),
    CONSTRAINT standard_connection_to_port_check CHECK (char_length(to_port) BETWEEN 1 AND 64)
);
CREATE INDEX IF NOT EXISTS standard_connection_standard_idx ON public.standard_connection (standard_id);
CREATE INDEX IF NOT EXISTS standard_connection_from_slot_idx ON public.standard_connection (from_slot_id);
-- An input takes one cable, and two positions with no input named are joined once.
CREATE UNIQUE INDEX IF NOT EXISTS standard_connection_input_key
    ON public.standard_connection (to_slot_id, to_position, to_port) WHERE to_port IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS standard_connection_pair_key
    ON public.standard_connection (from_slot_id, from_position, to_slot_id, to_position, kind) WHERE to_port IS NULL;
CREATE INDEX IF NOT EXISTS standard_connection_to_slot_idx ON public.standard_connection (to_slot_id);

-- A system's claim on a connection names the system and the standard's line it
-- came from. A claim by hand, proposal or backfill names neither, as before.
-- A line that is withdrawn leaves the claim, with no line, until a person
-- applies the removal on that system. A system that is deleted takes its claims
-- and leaves the cables: they belong to their components.
ALTER TABLE public.connection_claim
    ADD COLUMN IF NOT EXISTS system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    ADD COLUMN IF NOT EXISTS standard_connection_id uuid REFERENCES public.standard_connection(id) ON DELETE SET NULL;

-- Two systems can claim one connection, so the key takes the system in. The
-- rows already there have no system and stay as they are.
ALTER TABLE public.connection_claim DROP CONSTRAINT IF EXISTS connection_claim_pkey;
CREATE UNIQUE INDEX IF NOT EXISTS connection_claim_key
    ON public.connection_claim (connection_id, source, system_id) NULLS NOT DISTINCT;
-- One line holds one connection in one system.
CREATE UNIQUE INDEX IF NOT EXISTS connection_claim_line_key
    ON public.connection_claim (system_id, standard_connection_id) WHERE standard_connection_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS connection_claim_line_idx ON public.connection_claim (standard_connection_id);
-- A system's own claims, which its list reads and its delete takes with it.
CREATE INDEX IF NOT EXISTS connection_claim_system_idx ON public.connection_claim (system_id);

ALTER TABLE public.connection_claim DROP CONSTRAINT IF EXISTS connection_claim_source_check;
ALTER TABLE public.connection_claim ADD CONSTRAINT connection_claim_source_check
    CHECK (source IN ('hand', 'proposal', 'backfill', 'standard'));
ALTER TABLE public.connection_claim DROP CONSTRAINT IF EXISTS connection_claim_system_check;
ALTER TABLE public.connection_claim ADD CONSTRAINT connection_claim_system_check
    CHECK ((source = 'standard') = (system_id IS NOT NULL) AND (standard_connection_id IS NULL OR source = 'standard'));

-- migrate:down

DELETE FROM public.connection_claim WHERE source = 'standard';
ALTER TABLE public.connection_claim DROP CONSTRAINT IF EXISTS connection_claim_system_check;
ALTER TABLE public.connection_claim DROP CONSTRAINT IF EXISTS connection_claim_source_check;
ALTER TABLE public.connection_claim ADD CONSTRAINT connection_claim_source_check
    CHECK (source IN ('hand', 'proposal', 'backfill'));
DROP INDEX IF EXISTS public.connection_claim_key;
DROP INDEX IF EXISTS public.connection_claim_line_key;
DROP INDEX IF EXISTS public.connection_claim_line_idx;
DROP INDEX IF EXISTS public.connection_claim_system_idx;
ALTER TABLE public.connection_claim DROP COLUMN IF EXISTS system_id, DROP COLUMN IF EXISTS standard_connection_id;
ALTER TABLE public.connection_claim ADD CONSTRAINT connection_claim_pkey PRIMARY KEY (connection_id, source);
DROP TABLE IF EXISTS public.standard_connection;
