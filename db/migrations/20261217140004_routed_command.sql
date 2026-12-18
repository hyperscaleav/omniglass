-- migrate:up

-- A command sent through a relationship (#3633, Epic #3624). The row stays on
-- the component the person asked to command (the downstream), and says which
-- relationship it went through, what it acts on (its target, the downstream
-- for a management relationship) and which component's outpost sends it.
-- relationship_id has no foreign key: a relationship can be deleted with its
-- upstream, and its name is then read from relationship_history. The sending
-- component's delete clears via_component_id and keeps the command.
ALTER TABLE public.command ADD COLUMN IF NOT EXISTS relationship_type text;
ALTER TABLE public.command ADD COLUMN IF NOT EXISTS relationship_id uuid;
ALTER TABLE public.command ADD COLUMN IF NOT EXISTS target_kind text;
ALTER TABLE public.command ADD COLUMN IF NOT EXISTS target_id uuid;
ALTER TABLE public.command ADD COLUMN IF NOT EXISTS target_instance text;
ALTER TABLE public.command ADD COLUMN IF NOT EXISTS via_component_id uuid REFERENCES public.component(id) ON DELETE SET NULL;

ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_route_check;
ALTER TABLE public.command ADD CONSTRAINT command_route_check CHECK (
    (relationship_id IS NULL AND relationship_type IS NULL AND target_kind IS NULL AND target_id IS NULL
        AND target_instance IS NULL AND via_component_id IS NULL)
    OR (relationship_id IS NOT NULL AND relationship_type IS NOT NULL AND target_kind IN ('component', 'system')
        AND target_id IS NOT NULL AND owner_kind = 'component'));

-- What the sending component's outpost pulls by, and what its delete searches.
CREATE INDEX IF NOT EXISTS command_via_component_idx ON public.command (via_component_id, ts) WHERE via_component_id IS NOT NULL;
-- What a relationship's purge asks: does an unsettled command refer to it.
CREATE INDEX IF NOT EXISTS command_relationship_idx ON public.command (relationship_id) WHERE relationship_id IS NOT NULL;

-- What a routed command holds: one row per component whose reachability alarm
-- waits while the command takes it down, written when the command is first
-- delivered. It is the server's own record, so it holds an alarm whichever
-- outpost reads the component. downstream_instance is null for the whole
-- component. ended_at is set when the hold is over. power_lost is true when
-- the component lost its power, not only its link: its out-of-band endpoints
-- (a BMC) go down with it, so they are held too.
CREATE TABLE IF NOT EXISTS public.command_hold (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    command_id bigint NOT NULL REFERENCES public.command(id) ON DELETE CASCADE,
    component_id uuid NOT NULL REFERENCES public.component(id) ON DELETE CASCADE,
    downstream_instance text,
    power_lost boolean DEFAULT false NOT NULL,
    started_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    CONSTRAINT command_hold_key UNIQUE NULLS NOT DISTINCT (command_id, component_id, downstream_instance)
);
CREATE INDEX IF NOT EXISTS command_hold_component_idx ON public.command_hold (component_id, ended_at);
CREATE INDEX IF NOT EXISTS command_hold_live_idx ON public.command_hold (command_id) WHERE ended_at IS NULL;

-- A command's intended values keep their history when the command's own row
-- goes (its component was deleted and the value is on another owner): the link
-- is cleared, not the value.
--
-- The key and the CHECK are re-added NOT VALID, so neither reads the value
-- history under its lock. Every row already there was proven by the older,
-- stricter key and CHECK just dropped, so it holds the new ones too, and every
-- new row is checked on write. The index is built in the transaction, not
-- concurrently, for the reasons 20260813100000_property_system_owner_index.sql
-- gives.
DO $$
BEGIN
    IF to_regclass('public.metric_declared') IS NOT NULL THEN
        ALTER TABLE public.metric_declared ALTER COLUMN command_id DROP NOT NULL;
        ALTER TABLE public.metric_declared DROP CONSTRAINT IF EXISTS metric_declared_command_id_fkey;
        ALTER TABLE public.metric_declared ADD CONSTRAINT metric_declared_command_id_fkey
            FOREIGN KEY (command_id) REFERENCES public.command(id) ON DELETE SET NULL NOT VALID;
    END IF;
END $$;
ALTER TABLE public.property DROP CONSTRAINT IF EXISTS property_command_id_fkey;
ALTER TABLE public.property ADD CONSTRAINT property_command_id_fkey
    FOREIGN KEY (command_id) REFERENCES public.command(id) ON DELETE SET NULL NOT VALID;
ALTER TABLE public.property DROP CONSTRAINT IF EXISTS property_lineage_check;
ALTER TABLE public.property ADD CONSTRAINT property_lineage_check CHECK (
    (provenance = 'observed' AND event_id IS NULL AND command_id IS NULL)
    OR (provenance = 'calculated' AND source_rule IS NOT NULL AND event_id IS NULL AND command_id IS NULL)
    OR (provenance = 'intended' AND source_rule IS NULL)
    OR (provenance = 'declared' AND source_rule IS NULL AND event_id IS NULL AND command_id IS NULL)) NOT VALID;
-- A command's intended value is read by its command, and a command's delete
-- searches the values that name it.
CREATE INDEX IF NOT EXISTS property_command_idx ON public.property (command_id) WHERE command_id IS NOT NULL;

-- migrate:down

DROP INDEX IF EXISTS public.property_command_idx;
-- The older shape has no place for an intended value whose command is gone.
DELETE FROM public.property WHERE provenance = 'intended' AND command_id IS NULL;
DELETE FROM public.metric_declared WHERE command_id IS NULL;
ALTER TABLE public.property DROP CONSTRAINT IF EXISTS property_lineage_check;
ALTER TABLE public.property ADD CONSTRAINT property_lineage_check CHECK (
    (provenance = 'observed' AND event_id IS NULL AND command_id IS NULL)
    OR (provenance = 'calculated' AND source_rule IS NOT NULL AND event_id IS NULL AND command_id IS NULL)
    OR (provenance = 'intended' AND command_id IS NOT NULL AND source_rule IS NULL)
    OR (provenance = 'declared' AND source_rule IS NULL AND event_id IS NULL AND command_id IS NULL));
ALTER TABLE public.property DROP CONSTRAINT IF EXISTS property_command_id_fkey;
ALTER TABLE public.property ADD CONSTRAINT property_command_id_fkey FOREIGN KEY (command_id) REFERENCES public.command(id);
ALTER TABLE public.metric_declared DROP CONSTRAINT IF EXISTS metric_declared_command_id_fkey;
ALTER TABLE public.metric_declared ADD CONSTRAINT metric_declared_command_id_fkey FOREIGN KEY (command_id) REFERENCES public.command(id);
ALTER TABLE public.metric_declared ALTER COLUMN command_id SET NOT NULL;
DROP TABLE IF EXISTS public.command_hold;
DROP INDEX IF EXISTS public.command_relationship_idx;
DROP INDEX IF EXISTS public.command_via_component_idx;
ALTER TABLE public.command DROP CONSTRAINT IF EXISTS command_route_check;
ALTER TABLE public.command DROP COLUMN IF EXISTS via_component_id;
ALTER TABLE public.command DROP COLUMN IF EXISTS target_instance;
ALTER TABLE public.command DROP COLUMN IF EXISTS target_id;
ALTER TABLE public.command DROP COLUMN IF EXISTS target_kind;
ALTER TABLE public.command DROP COLUMN IF EXISTS relationship_id;
ALTER TABLE public.command DROP COLUMN IF EXISTS relationship_type;
