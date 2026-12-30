-- migrate:up

-- #4166: a dark port is grouped by what is plugged into it, so a round looks up
-- the connections on one port of a component. The index on the providing
-- component gains the port, and a switch with thousands of connections is no
-- longer read whole for each of its ports. Every read of the index it replaces
-- is served by its first two columns.
CREATE INDEX IF NOT EXISTS connection_edge_provider_port_idx ON public.connection_edge (provider_component_id, protocol, provider_port);
DROP INDEX IF EXISTS public.connection_edge_provider_idx;

-- migrate:down

CREATE INDEX IF NOT EXISTS connection_edge_provider_idx ON public.connection_edge (provider_component_id, protocol);
DROP INDEX IF EXISTS public.connection_edge_provider_port_idx;
