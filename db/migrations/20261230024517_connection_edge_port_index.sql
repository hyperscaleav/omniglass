-- migrate:up

-- #4166: a dark port is grouped by what is plugged into it, so a round looks up
-- the connections on one port of a component. With this index a switch with
-- thousands of connections is not read whole for each of its ports. The port
-- comes first on purpose. A lookup here always gives both, and with the
-- component first Postgres also lists a switch's ports by this index, one page
-- for each row, which costs more than the index on the component and protocol.
CREATE INDEX IF NOT EXISTS connection_edge_port_idx ON public.connection_edge (provider_port, provider_component_id);

-- migrate:down

DROP INDEX IF EXISTS public.connection_edge_port_idx;
