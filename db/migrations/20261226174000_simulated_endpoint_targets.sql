-- migrate:up

-- Aiming an endpoint at a simulated address asks which components already use it
-- (ADR-4076). This holds only the endpoints whose target could be one, in any
-- spelling, so the question never reads the endpoints of real components.
CREATE INDEX IF NOT EXISTS endpoint_sim_target_idx ON public.endpoint USING btree (component) WHERE (params ->> 'target') ~* '127\.60\.|ffff:';

-- migrate:down

DROP INDEX IF EXISTS public.endpoint_sim_target_idx;
