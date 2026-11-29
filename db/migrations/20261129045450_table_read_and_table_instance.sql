-- migrate:up
-- #2886 (ADR-2877 points 3 and 4): a records poll with no identity reads a
-- table on its own component, each row an instance. A row instance is live
-- while the latest complete read of its table contained it, so the server
-- keeps which rows each table's latest complete read saw.
--
-- table_read is one row per table: the endpoint whose task reads it and the
-- poll (its function name in the driver spec), with the time of its latest
-- complete read. table_instance is one row per row instance a complete read
-- of that table has seen, with the time it was last observed: a row is live
-- while its last_observed_at is the table's read_at. A row the latest read
-- lacks keeps its row here with its last observed time, which is what
-- #2887 grows into "missing since" and "ended" (a column each) without a
-- rewrite. Deleting the endpoint removes its tables and their rows.
CREATE TABLE IF NOT EXISTS public.table_read (
    endpoint_id uuid NOT NULL REFERENCES public.endpoint(id) ON DELETE CASCADE,
    function_name text NOT NULL,
    read_at timestamp with time zone NOT NULL,
    PRIMARY KEY (endpoint_id, function_name)
);

CREATE TABLE IF NOT EXISTS public.table_instance (
    endpoint_id uuid NOT NULL,
    function_name text NOT NULL,
    instance text NOT NULL,
    last_observed_at timestamp with time zone NOT NULL,
    PRIMARY KEY (endpoint_id, function_name, instance),
    FOREIGN KEY (endpoint_id, function_name) REFERENCES public.table_read(endpoint_id, function_name) ON DELETE CASCADE
);

-- Liveness asks about one instance on one endpoint, whatever table it is
-- a row of (driverEmitsSQL).
CREATE INDEX IF NOT EXISTS table_instance_endpoint_instance_idx
    ON public.table_instance USING btree (endpoint_id, instance);

-- migrate:down
DROP TABLE IF EXISTS public.table_instance;
DROP TABLE IF EXISTS public.table_read;
