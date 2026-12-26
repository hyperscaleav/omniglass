-- migrate:up

-- Aiming an endpoint at a simulated address asks which components already use it
-- (ADR-4076). This finds them by the address, the target without its port, and
-- holds only the endpoints in the simulated block, 127.60.0.0/16.
CREATE INDEX IF NOT EXISTS endpoint_sim_host_idx ON public.endpoint USING btree (split_part(params ->> 'target', ':', 1)) WHERE (params ->> 'target') LIKE '127.60.%';

-- migrate:down

DROP INDEX IF EXISTS public.endpoint_sim_host_idx;
