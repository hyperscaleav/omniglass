-- migrate:up

-- #3820: a service's delete preview, and the delete of a service by one whose
-- delete does not reach the whole fleet, ask of each component the service was
-- ever linked to whether it holds a line the service reported. Without the
-- service in an index beside the component, that walked every line of a
-- component the service reported nothing on. This one puts the component first
-- and the service after it, so the question is one probe, as
-- event_component_upstream_ts_idx makes it for an event.
--
-- Partial on the lines that name an upstream component, so a line a component
-- logged itself pays nothing for it. Deliberately NOT concurrently, for the
-- reasons 20260813100000_property_system_owner_index.sql gives (dbmate's
-- transaction, and no INVALID index left behind on a failed build).
CREATE INDEX IF NOT EXISTS log_line_component_upstream_idx
    ON public.log_line (component_id, upstream_component_id)
    WHERE upstream_component_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.log_line_component_upstream_idx;
