-- migrate:up

-- The management type (#3633, Epic #3624): a component (a service such as a
-- UCC platform, or a control processor) manages another component, so a
-- command or a declared value for it can be sent through the manager. It is on
-- one record the upstream lists, named by its key (a registered property
-- type) and value, where the value is the upstream instance; or on one of the
-- upstream's ports, where the port is the upstream instance and key and value
-- are empty. Each end is a component, and deleting either removes the row (the
-- history trigger records it). Ending one sets ended_at and keeps the row.
CREATE TABLE IF NOT EXISTS public.management_relationship (
    id uuid DEFAULT uuidv7() NOT NULL PRIMARY KEY,
    upstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    upstream_instance text NOT NULL,
    downstream_component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    downstream_instance text,
    key_id uuid REFERENCES public.property_type(id) ON DELETE RESTRICT,
    value text,
    by text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    CONSTRAINT management_relationship_not_itself_check CHECK (downstream_component_id <> upstream_component_id),
    CONSTRAINT management_relationship_downstream_instance_check CHECK (downstream_instance IS NULL),
    CONSTRAINT management_relationship_upstream_instance_check CHECK (char_length(upstream_instance) BETWEEN 1 AND 256),
    -- On a record both the key and the value name it, and its value is the
    -- instance; on a port neither is set.
    CONSTRAINT management_relationship_record_check CHECK (
        (key_id IS NULL AND value IS NULL) OR (key_id IS NOT NULL AND value IS NOT NULL AND upstream_instance = value)),
    CONSTRAINT management_relationship_by_check CHECK (by IN ('hand', 'proposal', 'match', 'derived', 'seed')),
    CONSTRAINT management_relationship_ended_check CHECK (ended_at IS NULL OR ended_at >= created_at)
);

-- One subject per record, or per port, of an upstream: a key and an instance
-- name a record, and an instance with no key names a port.
CREATE UNIQUE INDEX IF NOT EXISTS management_relationship_live_instance_key ON public.management_relationship
    (upstream_component_id, key_id, upstream_instance) NULLS NOT DISTINCT WHERE ended_at IS NULL;
-- A downstream's managers: what its commands route reads, and what its
-- delete's cascade searches.
CREATE INDEX IF NOT EXISTS management_relationship_downstream_idx ON public.management_relationship (downstream_component_id, ended_at);
-- The cascade from an upstream's delete reads its ended rows too.
CREATE INDEX IF NOT EXISTS management_relationship_upstream_idx ON public.management_relationship (upstream_component_id);
CREATE INDEX IF NOT EXISTS management_relationship_key_idx ON public.management_relationship (key_id);

CREATE OR REPLACE FUNCTION public.management_relationship_history() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    r public.management_relationship;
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
        SELECT name INTO down_name FROM public.component WHERE id = r.downstream_component_id;
        SELECT name INTO key_name FROM public.property_type WHERE id = r.key_id;
    END IF;
    INSERT INTO public.relationship_history (relationship_type, relationship_id, change,
        upstream_kind, upstream_id, upstream_name, upstream_instance,
        downstream_kind, downstream_id, downstream_name, downstream_instance, by, ended_at, extra)
    VALUES ('management', r.id, change,
        'component', r.upstream_component_id, coalesce(up_name, ''), r.upstream_instance,
        'component', r.downstream_component_id, coalesce(down_name, ''), r.downstream_instance,
        r."by", r.ended_at, jsonb_strip_nulls(jsonb_build_object('key', key_name, 'value', r.value)));
    RETURN NULL;
END
$$;

DROP TRIGGER IF EXISTS management_relationship_history ON public.management_relationship;
CREATE TRIGGER management_relationship_history
    AFTER INSERT OR UPDATE OR DELETE ON public.management_relationship
    FOR EACH ROW EXECUTE FUNCTION public.management_relationship_history();

-- migrate:down

DROP TRIGGER IF EXISTS management_relationship_history ON public.management_relationship;
DROP FUNCTION IF EXISTS public.management_relationship_history();
DROP TABLE IF EXISTS public.management_relationship;
