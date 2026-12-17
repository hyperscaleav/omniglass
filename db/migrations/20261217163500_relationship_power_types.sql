-- migrate:up

-- Power, connection, host and signal (#3634, Epic #3624): what a component
-- relies on, each type in its own table. They take the place of
-- component_dependency, whose rows a later migration copies here. Both ends
-- are components, and deleting either end removes the row (the history trigger
-- records it). Ending a relationship sets ended_at and keeps the row, so live
-- reads and uniqueness are partial indexes over the rows not ended.
-- quorum_group is on the types that allow a quorum: the relationships of one
-- downstream that name the same group back each other up.

-- Power: the upstream's outlet, PoE port or HDBaseT output feeds the
-- downstream, or one supply of it. The upstream always names what feeds it.
CREATE TABLE IF NOT EXISTS public.power_relationship (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    upstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    upstream_instance text NOT NULL,
    downstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    downstream_instance text,
    quorum_group text,
    by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    CONSTRAINT power_relationship_not_itself_check CHECK (downstream_component_id <> upstream_component_id),
    CONSTRAINT power_relationship_upstream_instance_check CHECK (char_length(upstream_instance) BETWEEN 1 AND 256),
    CONSTRAINT power_relationship_downstream_instance_check CHECK (char_length(downstream_instance) BETWEEN 1 AND 256),
    CONSTRAINT power_relationship_quorum_group_check CHECK (char_length(quorum_group) BETWEEN 1 AND 64),
    CONSTRAINT power_relationship_by_check CHECK (by IN ('hand', 'proposal', 'match', 'derived', 'seed')),
    CONSTRAINT power_relationship_ended_check CHECK (ended_at IS NULL OR ended_at >= created_at)
);

-- Connection: the downstream is reached through the upstream, on a port of it
-- (a switch) or on none (a gateway).
CREATE TABLE IF NOT EXISTS public.connection_relationship (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    upstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    upstream_instance text,
    downstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    downstream_instance text,
    quorum_group text,
    by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    CONSTRAINT connection_relationship_not_itself_check CHECK (downstream_component_id <> upstream_component_id),
    CONSTRAINT connection_relationship_upstream_instance_check CHECK (char_length(upstream_instance) BETWEEN 1 AND 256),
    CONSTRAINT connection_relationship_downstream_instance_check CHECK (downstream_instance IS NULL),
    CONSTRAINT connection_relationship_quorum_group_check CHECK (char_length(quorum_group) BETWEEN 1 AND 64),
    CONSTRAINT connection_relationship_by_check CHECK (by IN ('hand', 'proposal', 'match', 'derived', 'seed')),
    CONSTRAINT connection_relationship_ended_check CHECK (ended_at IS NULL OR ended_at >= created_at)
);

-- Host: the downstream runs on the upstream, in one of its card slots (a card
-- in a frame) or in none.
CREATE TABLE IF NOT EXISTS public.host_relationship (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    upstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    upstream_instance text,
    downstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    downstream_instance text,
    by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    CONSTRAINT host_relationship_not_itself_check CHECK (downstream_component_id <> upstream_component_id),
    CONSTRAINT host_relationship_upstream_instance_check CHECK (char_length(upstream_instance) BETWEEN 1 AND 256),
    CONSTRAINT host_relationship_downstream_instance_check CHECK (downstream_instance IS NULL),
    CONSTRAINT host_relationship_by_check CHECK (by IN ('hand', 'proposal', 'match', 'derived', 'seed')),
    CONSTRAINT host_relationship_ended_check CHECK (ended_at IS NULL OR ended_at >= created_at)
);

-- Signal: the upstream sends the downstream media, audio or control, from an
-- output of the one to an input of the other where they are known.
CREATE TABLE IF NOT EXISTS public.signal_relationship (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    upstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    upstream_instance text,
    downstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    downstream_instance text,
    carries text NOT NULL,
    quorum_group text,
    by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    CONSTRAINT signal_relationship_not_itself_check CHECK (downstream_component_id <> upstream_component_id),
    CONSTRAINT signal_relationship_upstream_instance_check CHECK (char_length(upstream_instance) BETWEEN 1 AND 256),
    CONSTRAINT signal_relationship_downstream_instance_check CHECK (char_length(downstream_instance) BETWEEN 1 AND 256),
    CONSTRAINT signal_relationship_carries_check CHECK (carries IN ('media', 'audio', 'control')),
    CONSTRAINT signal_relationship_quorum_group_check CHECK (char_length(quorum_group) BETWEEN 1 AND 64),
    CONSTRAINT signal_relationship_by_check CHECK (by IN ('hand', 'proposal', 'match', 'derived', 'seed')),
    CONSTRAINT signal_relationship_ended_check CHECK (ended_at IS NULL OR ended_at >= created_at)
);

-- One live relationship for two ends and their instances. The downstream
-- comes first, so this also finds what a component relies on.
CREATE UNIQUE INDEX IF NOT EXISTS power_relationship_live_key ON public.power_relationship
    (downstream_component_id, upstream_component_id, upstream_instance, downstream_instance) NULLS NOT DISTINCT WHERE ended_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS connection_relationship_live_key ON public.connection_relationship
    (downstream_component_id, upstream_component_id, upstream_instance) NULLS NOT DISTINCT WHERE ended_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS signal_relationship_live_key ON public.signal_relationship
    (downstream_component_id, upstream_component_id, upstream_instance, downstream_instance) NULLS NOT DISTINCT WHERE ended_at IS NULL;
-- A component runs on one host, which covers the pair too, and a card slot
-- holds one card. Any number of components run on a host in no card slot.
CREATE UNIQUE INDEX IF NOT EXISTS host_relationship_live_downstream_key ON public.host_relationship
    (downstream_component_id) WHERE ended_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS host_relationship_live_card_slot_key ON public.host_relationship
    (upstream_component_id, upstream_instance) WHERE ended_at IS NULL AND upstream_instance IS NOT NULL;

-- Each end's rows, the live ones for a read and all of them for the cascade
-- of that end's delete.
CREATE INDEX IF NOT EXISTS power_relationship_upstream_idx ON public.power_relationship (upstream_component_id, ended_at);
CREATE INDEX IF NOT EXISTS power_relationship_downstream_idx ON public.power_relationship (downstream_component_id, ended_at);
CREATE INDEX IF NOT EXISTS connection_relationship_upstream_idx ON public.connection_relationship (upstream_component_id, ended_at);
CREATE INDEX IF NOT EXISTS connection_relationship_downstream_idx ON public.connection_relationship (downstream_component_id, ended_at);
CREATE INDEX IF NOT EXISTS host_relationship_upstream_idx ON public.host_relationship (upstream_component_id, ended_at);
CREATE INDEX IF NOT EXISTS host_relationship_downstream_idx ON public.host_relationship (downstream_component_id, ended_at);
CREATE INDEX IF NOT EXISTS signal_relationship_upstream_idx ON public.signal_relationship (upstream_component_id, ended_at);
CREATE INDEX IF NOT EXISTS signal_relationship_downstream_idx ON public.signal_relationship (downstream_component_id, ended_at);

-- One history row for each write, as the other types have. These four join a
-- component to a component, so one function serves them; the trigger names the
-- type. A delete copies both names from the relationship's latest history row,
-- since the end is already gone.
CREATE OR REPLACE FUNCTION public.component_relationship_history() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    r record;
    last public.relationship_history;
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
        ELSIF OLD.ended_at IS NULL AND NEW.ended_at IS NOT NULL THEN
            change := 'ended';
        ELSE
            change := 'updated';
        END IF;
        SELECT name INTO up_name FROM public.component WHERE id = r.upstream_component_id;
        SELECT name INTO down_name FROM public.component WHERE id = r.downstream_component_id;
    END IF;
    INSERT INTO public.relationship_history (relationship_type, relationship_id, change,
        upstream_kind, upstream_id, upstream_name, upstream_instance,
        downstream_kind, downstream_id, downstream_name, downstream_instance, by, ended_at, extra)
    VALUES (TG_ARGV[0], r.id, change,
        'component', r.upstream_component_id, coalesce(up_name, ''), r.upstream_instance,
        'component', r.downstream_component_id, coalesce(down_name, ''), r.downstream_instance,
        r."by", r.ended_at,
        jsonb_strip_nulls(jsonb_build_object('carries', to_jsonb(r) -> 'carries', 'quorum_group', to_jsonb(r) -> 'quorum_group')));
    RETURN NULL;
END
$$;

DROP TRIGGER IF EXISTS power_relationship_history ON public.power_relationship;
CREATE TRIGGER power_relationship_history
    AFTER INSERT OR UPDATE OR DELETE ON public.power_relationship
    FOR EACH ROW EXECUTE FUNCTION public.component_relationship_history('power');
DROP TRIGGER IF EXISTS connection_relationship_history ON public.connection_relationship;
CREATE TRIGGER connection_relationship_history
    AFTER INSERT OR UPDATE OR DELETE ON public.connection_relationship
    FOR EACH ROW EXECUTE FUNCTION public.component_relationship_history('connection');
DROP TRIGGER IF EXISTS host_relationship_history ON public.host_relationship;
CREATE TRIGGER host_relationship_history
    AFTER INSERT OR UPDATE OR DELETE ON public.host_relationship
    FOR EACH ROW EXECUTE FUNCTION public.component_relationship_history('host');
DROP TRIGGER IF EXISTS signal_relationship_history ON public.signal_relationship;
CREATE TRIGGER signal_relationship_history
    AFTER INSERT OR UPDATE OR DELETE ON public.signal_relationship
    FOR EACH ROW EXECUTE FUNCTION public.component_relationship_history('signal');

-- migrate:down

DROP TABLE IF EXISTS public.signal_relationship;
DROP TABLE IF EXISTS public.host_relationship;
DROP TABLE IF EXISTS public.connection_relationship;
DROP TABLE IF EXISTS public.power_relationship;
DROP FUNCTION IF EXISTS public.component_relationship_history();
