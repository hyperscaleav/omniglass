-- migrate:up

-- #3206 (epic #3200, ADR-3200): a slot declares what it should be, so a
-- standard rule can evaluate what its members report against it. A small fixed
-- set of declarations for now (the architect's ruling of 2026-12-05):
-- expected_input, the input a display or projector slot is expected to show,
-- declared on the slot (a standard's, or a system's own) ...
ALTER TABLE public.system_slot ADD COLUMN IF NOT EXISTS expected_input text;

-- ... and overridable per system, on the system's side of a standard's slot,
-- so an override survives a change of the standard's default (live
-- conformance, as a contract property's override does).
CREATE TABLE IF NOT EXISTS public.system_slot_override (
    system_id uuid NOT NULL REFERENCES public.system(id) ON DELETE CASCADE,
    slot_id uuid NOT NULL REFERENCES public.system_slot(id) ON DELETE CASCADE,
    expected_input text,
    updated_at timestamp with time zone NOT NULL DEFAULT now(),
    PRIMARY KEY (system_id, slot_id)
);

-- route_instance, the control processor output that feeds a member of a
-- display or projector slot, is set on the system's assignment: output
-- numbering is per installation, and a multi-member slot's members are fed
-- by different outputs.
ALTER TABLE public.system_slot_assignment ADD COLUMN IF NOT EXISTS route_instance text;

-- migrate:down

ALTER TABLE public.system_slot_assignment DROP COLUMN IF EXISTS route_instance;
DROP TABLE IF EXISTS public.system_slot_override;
ALTER TABLE public.system_slot DROP COLUMN IF EXISTS expected_input;
