-- migrate:up

-- Two lookups need an index of their own beside the live record index, which
-- leaves ended relationships out: deleting a component removes every
-- relationship it is the upstream of, and deleting a record key is refused
-- while a relationship uses it, the ended ones too. Each index now holds the
-- whole record, its upstream, key and value, and not only the column its
-- lookup starts from (#3760). A lookup of one record then reads that record
-- whichever index Postgres picks. With one column, Postgres can pick it when
-- its statistics are out of date, as they are while the matching pass makes
-- thousands of links, and read every relationship of a service, or of a key,
-- for each record.
CREATE INDEX IF NOT EXISTS observation_relationship_upstream_record_idx ON public.observation_relationship (upstream_component_id, key_id, value);
DROP INDEX IF EXISTS public.observation_relationship_upstream_component_idx;
CREATE INDEX IF NOT EXISTS observation_relationship_key_record_idx ON public.observation_relationship (key_id, upstream_component_id, value);
DROP INDEX IF EXISTS public.observation_relationship_key_idx;

-- migrate:down

CREATE INDEX IF NOT EXISTS observation_relationship_key_idx ON public.observation_relationship (key_id);
DROP INDEX IF EXISTS public.observation_relationship_key_record_idx;
CREATE INDEX IF NOT EXISTS observation_relationship_upstream_component_idx ON public.observation_relationship (upstream_component_id);
DROP INDEX IF EXISTS public.observation_relationship_upstream_record_idx;
