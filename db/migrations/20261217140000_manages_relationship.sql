-- migrate:up

-- The observation type is now called manages (ADR-3624 decision 12, #3633):
-- one component manages another component or a system, on one record it
-- reports. This is a rename and nothing else. The table, its live-record
-- table, every index and constraint named after them, and the history trigger
-- take the new name; every row keeps its id, its values and its creation time.
-- The relationship history's rows say manages for the type, so a past row reads
-- as the type its relationship is now. Each step checks the catalog first, so
-- the file is safe to run twice and safe on a database that already has the new
-- names.

DO $$
BEGIN
    IF to_regclass('public.observation_relationship') IS NOT NULL
       AND to_regclass('public.manages_relationship') IS NULL THEN
        ALTER TABLE public.observation_relationship RENAME TO manages_relationship;
    END IF;
    IF to_regclass('public.observation_relationship_live') IS NOT NULL
       AND to_regclass('public.manages_relationship_live') IS NULL THEN
        ALTER TABLE public.observation_relationship_live RENAME TO manages_relationship_live;
    END IF;
END $$;

-- Every index and constraint of the two tables that carries the old name.
DO $$
DECLARE
    r record;
BEGIN
    FOR r IN SELECT c.relname AS old_name, replace(c.relname, 'observation_relationship', 'manages_relationship') AS new_name
        FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
        WHERE n.nspname = 'public' AND c.relkind = 'i' AND c.relname LIKE 'observation\_relationship%' LOOP
        IF to_regclass('public.' || quote_ident(r.new_name)) IS NULL THEN
            EXECUTE format('ALTER INDEX public.%I RENAME TO %I', r.old_name, r.new_name);
        END IF;
    END LOOP;
    FOR r IN SELECT t.relname AS tbl, k.conname AS old_name, replace(k.conname, 'observation_relationship', 'manages_relationship') AS new_name
        FROM pg_constraint k JOIN pg_class t ON t.oid = k.conrelid JOIN pg_namespace n ON n.oid = t.relnamespace
        WHERE n.nspname = 'public' AND t.relname IN ('manages_relationship', 'manages_relationship_live')
            AND k.conname LIKE 'observation\_relationship%' LOOP
        IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = format('public.%I', r.tbl)::regclass AND conname = r.new_name) THEN
            EXECUTE format('ALTER TABLE public.%I RENAME CONSTRAINT %I TO %I', r.tbl, r.old_name, r.new_name);
        END IF;
    END LOOP;
END $$;

-- The history trigger, written again under the new name and writing the new
-- type name.
DROP TRIGGER IF EXISTS observation_relationship_history ON public.manages_relationship;
DROP FUNCTION IF EXISTS public.observation_relationship_history();

CREATE OR REPLACE FUNCTION public.manages_relationship_history() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    r public.manages_relationship;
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
    VALUES ('manages', r.id, change,
        'component', r.upstream_component_id, coalesce(up_name, ''), r.upstream_instance,
        down_kind, coalesce(r.downstream_component_id, r.downstream_system_id), coalesce(down_name, ''), r.downstream_instance,
        r."by", r.ended_at, jsonb_build_object('key', key_name, 'value', r.value));
    RETURN NULL;
END
$$;

DROP TRIGGER IF EXISTS manages_relationship_history ON public.manages_relationship;
CREATE TRIGGER manages_relationship_history
    AFTER INSERT OR UPDATE OR DELETE ON public.manages_relationship
    FOR EACH ROW EXECUTE FUNCTION public.manages_relationship_history();

UPDATE public.relationship_history SET relationship_type = 'manages' WHERE relationship_type = 'observation';

-- The relationship view, naming the type by its new name.
CREATE OR REPLACE VIEW public.relationship AS
SELECT 'manages'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    CASE WHEN r.downstream_component_id IS NOT NULL THEN 'component'::text ELSE 'system'::text END AS downstream_kind,
    COALESCE(r.downstream_component_id, r.downstream_system_id) AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    r.key_id,
    r.value
  FROM public.manages_relationship r
  WHERE r.ended_at IS NULL;

-- migrate:down

CREATE OR REPLACE VIEW public.relationship AS
SELECT 'observation'::text AS relationship_type,
    r.id,
    'component'::text AS upstream_kind,
    r.upstream_component_id AS upstream_id,
    r.upstream_instance,
    CASE WHEN r.downstream_component_id IS NOT NULL THEN 'component'::text ELSE 'system'::text END AS downstream_kind,
    COALESCE(r.downstream_component_id, r.downstream_system_id) AS downstream_id,
    r.downstream_instance,
    r.by,
    r.created_at,
    r.key_id,
    r.value
  FROM public.manages_relationship r
  WHERE r.ended_at IS NULL;

UPDATE public.relationship_history SET relationship_type = 'observation' WHERE relationship_type = 'manages';

DROP TRIGGER IF EXISTS manages_relationship_history ON public.manages_relationship;
DROP FUNCTION IF EXISTS public.manages_relationship_history();

DO $$
DECLARE
    r record;
BEGIN
    FOR r IN SELECT t.relname AS tbl, k.conname AS old_name, replace(k.conname, 'manages_relationship', 'observation_relationship') AS new_name
        FROM pg_constraint k JOIN pg_class t ON t.oid = k.conrelid JOIN pg_namespace n ON n.oid = t.relnamespace
        WHERE n.nspname = 'public' AND t.relname IN ('manages_relationship', 'manages_relationship_live')
            AND k.conname LIKE 'manages\_relationship%' LOOP
        IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid = format('public.%I', r.tbl)::regclass AND conname = r.new_name) THEN
            EXECUTE format('ALTER TABLE public.%I RENAME CONSTRAINT %I TO %I', r.tbl, r.old_name, r.new_name);
        END IF;
    END LOOP;
    FOR r IN SELECT c.relname AS old_name, replace(c.relname, 'manages_relationship', 'observation_relationship') AS new_name
        FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
        WHERE n.nspname = 'public' AND c.relkind = 'i' AND c.relname LIKE 'manages\_relationship%' LOOP
        IF to_regclass('public.' || quote_ident(r.new_name)) IS NULL THEN
            EXECUTE format('ALTER INDEX public.%I RENAME TO %I', r.old_name, r.new_name);
        END IF;
    END LOOP;
    IF to_regclass('public.manages_relationship_live') IS NOT NULL
       AND to_regclass('public.observation_relationship_live') IS NULL THEN
        ALTER TABLE public.manages_relationship_live RENAME TO observation_relationship_live;
    END IF;
    IF to_regclass('public.manages_relationship') IS NOT NULL
       AND to_regclass('public.observation_relationship') IS NULL THEN
        ALTER TABLE public.manages_relationship RENAME TO observation_relationship;
    END IF;
END $$;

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

CREATE TRIGGER observation_relationship_history
    AFTER INSERT OR UPDATE OR DELETE ON public.observation_relationship
    FOR EACH ROW EXECUTE FUNCTION public.observation_relationship_history();
