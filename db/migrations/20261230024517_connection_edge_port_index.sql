-- migrate:up

-- #4166: a dark port is grouped by what is plugged into it, so a round looks up
-- the connections on one port of a component. With this index a switch with
-- thousands of connections is not read whole for each of its ports. The index
-- on the component alone stays: it is smaller, and the other reads (what a
-- command holds, what a poll goes through) want every connection of a
-- component. With only the wider one Postgres reads the whole table instead.
CREATE INDEX IF NOT EXISTS connection_edge_provider_port_idx ON public.connection_edge (provider_component_id, protocol, provider_port);

-- migrate:down

DROP INDEX IF EXISTS public.connection_edge_provider_port_idx;
