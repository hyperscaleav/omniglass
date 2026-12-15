-- migrate:up

-- The relationship model, phase 0 (#3632, Epic #3624): the type catalog, the
-- observation type's own table, when each observation's record was last
-- reported, and the history every relationship write leaves.

-- The relationship type catalog: one row per type, every fact about the type
-- a column. Boot seed only (internal/relationship/types.yaml): the table has
-- no operator write path, so the seed holds it to the shipped list and
-- deletes a row that drops out (the reconcile-and-delete carve-out).
CREATE TABLE IF NOT EXISTS public.relationship_type (
    name text PRIMARY KEY,
    upstream_verb text NOT NULL,
    downstream_verb text NOT NULL,
    upstream_kinds text[] NOT NULL,
    downstream_kinds text[] NOT NULL,
    upstream_instances text[] NOT NULL DEFAULT '{}',
    downstream_instances text[] NOT NULL DEFAULT '{}',
    per_upstream_instance integer,
    per_downstream integer,
    extra_columns text[] NOT NULL DEFAULT '{}',
    upstream_permission text NOT NULL,
    on_delete_upstream text NOT NULL,
    on_delete_downstream text NOT NULL,
    quorum_allowed boolean NOT NULL DEFAULT false,
    fills_slots boolean NOT NULL DEFAULT false,
    proposals boolean NOT NULL DEFAULT false,
    freshness text NOT NULL,
    behaviors jsonb NOT NULL DEFAULT '[]',
    CONSTRAINT relationship_type_upstream_permission_check CHECK (upstream_permission IN ('read', 'update')),
    CONSTRAINT relationship_type_on_delete_check CHECK (
        on_delete_upstream IN ('removed', 'refused_while_filling', 'refused')
        AND on_delete_downstream IN ('removed', 'refused_while_filling', 'refused')),
    CONSTRAINT relationship_type_limits_check CHECK (
        (per_upstream_instance IS NULL OR per_upstream_instance >= 1)
        AND (per_downstream IS NULL OR per_downstream >= 1))
);

-- An observation relationship: a component (a service such as a UCC platform)
-- observes a system, or in a later phase a component, on one record it
-- reports. The record is named by its key (a registered property type, as an
-- identity binding's match key) and value, and is the upstream instance. Each
-- end is a typed pair of nullable foreign keys, exactly one set; deleting
-- either end removes the row (the history trigger records it). Ending one
-- sets ended_at and keeps the row, so live reads and uniqueness are partial
-- indexes over the rows not ended.
CREATE TABLE IF NOT EXISTS public.observation_relationship (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    upstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    upstream_instance text NOT NULL,
    downstream_component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    downstream_system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    downstream_instance text,
    key_id uuid NOT NULL REFERENCES public.property_type(id) ON DELETE RESTRICT,
    value text NOT NULL,
    by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    CONSTRAINT observation_relationship_downstream_check CHECK (
        (downstream_component_id IS NULL) <> (downstream_system_id IS NULL)),
    CONSTRAINT observation_relationship_not_itself_check CHECK (
        downstream_component_id IS NULL OR downstream_component_id <> upstream_component_id),
    CONSTRAINT observation_relationship_downstream_instance_check CHECK (downstream_instance IS NULL),
    CONSTRAINT observation_relationship_value_check CHECK (char_length(value) BETWEEN 1 AND 256),
    CONSTRAINT observation_relationship_upstream_instance_check CHECK (char_length(upstream_instance) BETWEEN 1 AND 256),
    -- An observation's instance is its record, named by the record's value.
    CONSTRAINT observation_relationship_record_instance_check CHECK (upstream_instance = value),
    CONSTRAINT observation_relationship_by_check CHECK (by IN ('hand', 'proposal', 'match', 'derived', 'seed')),
    CONSTRAINT observation_relationship_ended_check CHECK (ended_at IS NULL OR ended_at >= created_at)
);

-- A record is its key and its value together, so one service may report one
-- value under two keys as two records. Each live record has one subject. The
-- record is the upstream's instance (upstream_instance is the value), so this
-- one index is also the one live relationship per pair of ends and instance.
CREATE UNIQUE INDEX IF NOT EXISTS observation_relationship_live_record_key ON public.observation_relationship
    (upstream_component_id, key_id, value) WHERE ended_at IS NULL;
-- A downstream's relationships, live (ended_at IS NULL) or all of them for
-- its delete's cascade, are searched by these.
CREATE INDEX IF NOT EXISTS observation_relationship_downstream_component_idx ON public.observation_relationship (downstream_component_id, ended_at)
    WHERE downstream_component_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS observation_relationship_downstream_system_idx ON public.observation_relationship (downstream_system_id, ended_at)
    WHERE downstream_system_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS observation_relationship_key_idx ON public.observation_relationship (key_id);

-- When the upstream last reported each observation's record (absorbs PR
-- #3607's last-named stamp): one row per relationship whose record a batch
-- has named, stamped by the server's clock, coalesced as endpoint_live is so
-- ingest pays one statement per batch. Kept off the relationship's own row,
-- which an operator writes, so ingest never waits on that write.
CREATE TABLE IF NOT EXISTS public.observation_relationship_live (
    relationship_id uuid PRIMARY KEY REFERENCES public.observation_relationship(id) ON DELETE CASCADE,
    last_reported_at timestamp with time zone NOT NULL
);

-- One row per write to any relationship table, written by a trigger, so a
-- cascade is recorded too. Both ends' names are copied at the write, since a
-- relationship outlives neither end's name: a delete copies them from the
-- relationship's latest history row, the end being already gone. Other rows
-- that refer to a relationship by (type, id) read its names here once it is
-- gone. A :purge removes a relationship's rows here with it.
CREATE TABLE IF NOT EXISTS public.relationship_history (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    relationship_type text NOT NULL,
    relationship_id uuid NOT NULL,
    change text NOT NULL,
    at timestamp with time zone DEFAULT now() NOT NULL,
    upstream_kind text NOT NULL,
    upstream_id uuid NOT NULL,
    upstream_name text NOT NULL,
    upstream_instance text,
    downstream_kind text NOT NULL,
    downstream_id uuid NOT NULL,
    downstream_name text NOT NULL,
    downstream_instance text,
    by text NOT NULL,
    ended_at timestamp with time zone,
    extra jsonb NOT NULL DEFAULT '{}',
    CONSTRAINT relationship_history_change_check CHECK (change IN ('created', 'updated', 'ended', 'deleted'))
);
CREATE INDEX IF NOT EXISTS relationship_history_relationship_idx ON public.relationship_history (relationship_id, id);

CREATE OR REPLACE FUNCTION public.observation_relationship_history() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    r public.observation_relationship;
    last public.relationship_history;
    up_name text;
    down_kind text;
    down_name text;
    key_name text;
    change text;
BEGIN
    IF TG_OP = 'DELETE' THEN
        r := OLD;
        change := 'deleted';
    ELSE
        r := NEW;
        IF TG_OP = 'INSERT' THEN
            change := 'created';
        ELSIF OLD.ended_at IS NULL AND NEW.ended_at IS NOT NULL THEN
            change := 'ended';
        ELSE
            change := 'updated';
        END IF;
    END IF;
    down_kind := CASE WHEN r.downstream_system_id IS NOT NULL THEN 'system' ELSE 'component' END;
    IF TG_OP = 'DELETE' THEN
        SELECT * INTO last FROM public.relationship_history h
            WHERE h.relationship_id = r.id ORDER BY h.id DESC LIMIT 1;
        up_name := last.upstream_name;
        down_name := last.downstream_name;
        key_name := last.extra ->> 'key';
    ELSE
        SELECT name INTO up_name FROM public.component WHERE id = r.upstream_component_id;
        IF down_kind = 'system' THEN
            SELECT name INTO down_name FROM public.system WHERE id = r.downstream_system_id;
        ELSE
            SELECT name INTO down_name FROM public.component WHERE id = r.downstream_component_id;
        END IF;
        SELECT name INTO key_name FROM public.property_type WHERE id = r.key_id;
    END IF;
    INSERT INTO public.relationship_history (relationship_type, relationship_id, change,
        upstream_kind, upstream_id, upstream_name, upstream_instance,
        downstream_kind, downstream_id, downstream_name, downstream_instance, by, ended_at, extra)
    VALUES ('observation', r.id, change,
        'component', r.upstream_component_id, coalesce(up_name, ''), r.upstream_instance,
        down_kind, coalesce(r.downstream_component_id, r.downstream_system_id), coalesce(down_name, ''), r.downstream_instance,
        r."by", r.ended_at, jsonb_build_object('key', key_name, 'value', r.value));
    RETURN NULL;
END
$$;

DROP TRIGGER IF EXISTS observation_relationship_history ON public.observation_relationship;
CREATE TRIGGER observation_relationship_history
    AFTER INSERT OR UPDATE OR DELETE ON public.observation_relationship
    FOR EACH ROW EXECUTE FUNCTION public.observation_relationship_history();

-- migrate:down

DROP TRIGGER IF EXISTS observation_relationship_history ON public.observation_relationship;
DROP FUNCTION IF EXISTS public.observation_relationship_history();
DROP TABLE IF EXISTS public.relationship_history;
DROP TABLE IF EXISTS public.observation_relationship_live;
DROP TABLE IF EXISTS public.observation_relationship;
DROP TABLE IF EXISTS public.relationship_type;
