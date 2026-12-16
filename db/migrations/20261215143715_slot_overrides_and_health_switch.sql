-- migrate:up

-- #3697 (feature #3645): a system's health comes from its alarms, and rules
-- say what a fault in a slot means.

-- A slot's impact goes, with no conversion: the shipped rules read the
-- alarms on its members and its quorum instead.
ALTER TABLE public.system_slot DROP COLUMN IF EXISTS impact;

-- A slot's quorum may be 0: the system does not need it.
ALTER TABLE public.system_slot DROP CONSTRAINT IF EXISTS system_role_quorum_check;
ALTER TABLE public.system_slot DROP CONSTRAINT IF EXISTS system_slot_quorum_check;
ALTER TABLE public.system_slot ADD CONSTRAINT system_slot_quorum_check CHECK (quorum >= 0);

-- A system can override a slot's quorum beside its expected input, each set
-- and withdrawn on its own. A null column inherits the declaration's; a row
-- with every column null is not kept.
ALTER TABLE public.system_slot_override ADD COLUMN IF NOT EXISTS quorum integer;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'system_slot_override_quorum_check') THEN
    ALTER TABLE public.system_slot_override ADD CONSTRAINT system_slot_override_quorum_check
      CHECK (quorum IS NULL OR quorum >= 0);
  END IF;
END $$;

-- The switch to health from alarms alone: one row, kept only on an install
-- upgraded from health worked out from slots. mode is 'slots' until the
-- switch, while each system keeps the health it had, then 'alarms'.
-- rules_bound_at is when the boot seed first bound the shipped rules at the
-- platform, and the switch waits until no due mark made at or before it
-- remains, or until a limit after it has passed. A system still marked then
-- keeps the health it had until it is evaluated. No row reads as 'alarms': a fresh install starts switched.
CREATE TABLE IF NOT EXISTS public.system_health_switch (
    id boolean PRIMARY KEY DEFAULT true CHECK (id),
    mode text NOT NULL CHECK (mode IN ('slots', 'alarms')),
    rules_bound_at timestamp with time zone,
    switched_at timestamp with time zone
);

-- migrate:down

DROP TABLE IF EXISTS public.system_health_switch;
DELETE FROM public.system_slot_override WHERE expected_input IS NULL;
ALTER TABLE public.system_slot_override DROP CONSTRAINT IF EXISTS system_slot_override_quorum_check;
ALTER TABLE public.system_slot_override DROP COLUMN IF EXISTS quorum;
ALTER TABLE public.system_slot DROP CONSTRAINT IF EXISTS system_slot_quorum_check;
UPDATE public.system_slot SET quorum = 1 WHERE quorum < 1;
ALTER TABLE public.system_slot ADD CONSTRAINT system_role_quorum_check CHECK (quorum >= 1);
ALTER TABLE public.system_slot ADD COLUMN IF NOT EXISTS impact text DEFAULT 'degraded' NOT NULL;
DO $$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'system_role_impact_check') THEN
    ALTER TABLE public.system_slot ADD CONSTRAINT system_role_impact_check
      CHECK (impact IN ('outage', 'degraded', 'none'));
  END IF;
END $$;
