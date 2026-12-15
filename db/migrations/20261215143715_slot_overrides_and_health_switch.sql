-- migrate:up

-- #3656 (feature #3645): a system's health comes from its alarms, and two
-- shipped rules check every slot.

-- A system can override a slot's impact and quorum beside its expected
-- input, each set and withdrawn on its own. A null column inherits the
-- declaration's; a row with every column null is not kept.
ALTER TABLE public.system_slot_override ADD COLUMN IF NOT EXISTS impact text;
ALTER TABLE public.system_slot_override ADD COLUMN IF NOT EXISTS quorum integer;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'system_slot_override_impact_check') THEN
    ALTER TABLE public.system_slot_override ADD CONSTRAINT system_slot_override_impact_check
      CHECK (impact IS NULL OR impact IN ('outage', 'degraded', 'none'));
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'system_slot_override_quorum_check') THEN
    ALTER TABLE public.system_slot_override ADD CONSTRAINT system_slot_override_quorum_check
      CHECK (quorum IS NULL OR quorum >= 1);
  END IF;
END $$;

-- The switch to health from alarms alone: one row, kept only on an install
-- upgraded from health worked out from slots. mode is what a system's health
-- reads ('slots' until the switch, then 'alarms'); slot_rules_bound_at is
-- when the boot seed first bound the two shipped slot rules at the platform,
-- and the switch waits until no due mark made at or before it remains.
-- No row reads as 'alarms': a fresh install starts switched.
CREATE TABLE IF NOT EXISTS public.system_health_switch (
    id boolean PRIMARY KEY DEFAULT true CHECK (id),
    mode text NOT NULL CHECK (mode IN ('slots', 'alarms')),
    slot_rules_bound_at timestamp with time zone,
    switched_at timestamp with time zone
);

-- migrate:down

DROP TABLE IF EXISTS public.system_health_switch;
DELETE FROM public.system_slot_override WHERE expected_input IS NULL;
ALTER TABLE public.system_slot_override DROP CONSTRAINT IF EXISTS system_slot_override_quorum_check;
ALTER TABLE public.system_slot_override DROP CONSTRAINT IF EXISTS system_slot_override_impact_check;
ALTER TABLE public.system_slot_override DROP COLUMN IF EXISTS quorum;
ALTER TABLE public.system_slot_override DROP COLUMN IF EXISTS impact;
