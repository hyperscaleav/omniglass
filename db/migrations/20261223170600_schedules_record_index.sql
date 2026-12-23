-- migrate:up

-- When a link starts is read from the record's earlier links, the ended ones too
-- (#3889), and the live record index leaves those out. With only the service in
-- its index, that read went through every schedules relationship the service ever
-- had, for each new one. This index holds the whole record, its upstream, key and
-- value, so it reads that record alone. It serves what the old one did: deleting a
-- component removes every relationship it is the upstream of. manages_relationship
-- has had the same since #3760.
CREATE INDEX IF NOT EXISTS schedules_relationship_upstream_record_idx ON public.schedules_relationship (upstream_component_id, key_id, value);
DROP INDEX IF EXISTS public.schedules_relationship_upstream_component_idx;

-- migrate:down

CREATE INDEX IF NOT EXISTS schedules_relationship_upstream_component_idx ON public.schedules_relationship (upstream_component_id);
DROP INDEX IF EXISTS public.schedules_relationship_upstream_record_idx;
