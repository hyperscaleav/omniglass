-- migrate:up

-- The schedules type (#3633, ADR-3624 decision 2): a booking service schedules
-- a system (a room) on one record it reports, named by its key (a registered
-- property type) and its value, the calendar resource ID, which is also the
-- upstream instance. It is added bare: rows and their history. Its rows place
-- the booking service's records on rooms as manages rows place a managing
-- component's; booking slot fills come later (#3062). Deleting either end
-- removes the row (the history trigger records it). Ending one sets ended_at
-- and keeps the row, so live reads and uniqueness are partial indexes over the
-- rows not ended.
CREATE TABLE IF NOT EXISTS public.schedules_relationship (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    upstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    upstream_instance text NOT NULL,
    downstream_system_id uuid NOT NULL REFERENCES public.system(id) ON DELETE CASCADE,
    downstream_instance text,
    key_id uuid NOT NULL REFERENCES public.property_type(id) ON DELETE RESTRICT,
    value text NOT NULL,
    by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    CONSTRAINT schedules_relationship_downstream_instance_check CHECK (downstream_instance IS NULL),
    CONSTRAINT schedules_relationship_value_check CHECK (char_length(value) BETWEEN 1 AND 256),
    CONSTRAINT schedules_relationship_upstream_instance_check CHECK (char_length(upstream_instance) BETWEEN 1 AND 256),
    -- The instance is the record, named by the record's value.
    CONSTRAINT schedules_relationship_record_instance_check CHECK (upstream_instance = value),
    CONSTRAINT schedules_relationship_by_check CHECK (by IN ('hand', 'proposal', 'match', 'derived', 'seed')),
    CONSTRAINT schedules_relationship_ended_check CHECK (ended_at IS NULL OR ended_at >= created_at)
);

-- Each live record has one subject (its key and value on one upstream).
CREATE UNIQUE INDEX IF NOT EXISTS schedules_relationship_live_record_key ON public.schedules_relationship
    (upstream_component_id, key_id, value) WHERE ended_at IS NULL;
-- A system's relationships, live or all of them for its delete's cascade.
CREATE INDEX IF NOT EXISTS schedules_relationship_downstream_system_idx ON public.schedules_relationship (downstream_system_id, ended_at);
-- Deleting the upstream removes every row it is the upstream of, the ended ones too.
CREATE INDEX IF NOT EXISTS schedules_relationship_upstream_component_idx ON public.schedules_relationship (upstream_component_id);
CREATE INDEX IF NOT EXISTS schedules_relationship_key_idx ON public.schedules_relationship (key_id);

CREATE OR REPLACE FUNCTION public.schedules_relationship_history() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    r public.schedules_relationship;
    last public.relationship_history;
    up_name text;
    down_name text;
    key_name text;
    change text;
BEGIN
    IF TG_OP = 'DELETE' THEN
        r := OLD;
        change := 'deleted';
        SELECT * INTO last FROM public.relationship_history h
            WHERE h.relationship_id = r.id ORDER BY h.id DESC LIMIT 1;
        up_name := last.upstream_name;
        down_name := last.downstream_name;
        key_name := last.extra ->> 'key';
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
        SELECT name INTO down_name FROM public.system WHERE id = r.downstream_system_id;
        SELECT name INTO key_name FROM public.property_type WHERE id = r.key_id;
    END IF;
    INSERT INTO public.relationship_history (relationship_type, relationship_id, change,
        upstream_kind, upstream_id, upstream_name, upstream_instance,
        downstream_kind, downstream_id, downstream_name, downstream_instance, by, ended_at, extra)
    VALUES ('schedules', r.id, change,
        'component', r.upstream_component_id, coalesce(up_name, ''), r.upstream_instance,
        'system', r.downstream_system_id, coalesce(down_name, ''), r.downstream_instance,
        r."by", r.ended_at, jsonb_build_object('key', key_name, 'value', r.value));
    RETURN NULL;
END
$$;

DROP TRIGGER IF EXISTS schedules_relationship_history ON public.schedules_relationship;
CREATE TRIGGER schedules_relationship_history
    AFTER INSERT OR UPDATE OR DELETE ON public.schedules_relationship
    FOR EACH ROW EXECUTE FUNCTION public.schedules_relationship_history();

-- migrate:down

DROP TRIGGER IF EXISTS schedules_relationship_history ON public.schedules_relationship;
DROP FUNCTION IF EXISTS public.schedules_relationship_history();
DROP TABLE IF EXISTS public.schedules_relationship;
