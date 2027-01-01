-- migrate:up

-- A correlation rule of type related_to (#4198, ADR-4198) links two events and
-- only shows them together. It may name an event type on either side, and may
-- join two events of one system, which has no protocol.
ALTER TABLE public.correlation_rule DROP CONSTRAINT IF EXISTS correlation_rule_type_check;
ALTER TABLE public.correlation_rule ADD CONSTRAINT correlation_rule_type_check CHECK (type IN ('caused_by', 'related_to'));
ALTER TABLE public.correlation_rule DROP CONSTRAINT IF EXISTS correlation_rule_side_check;
ALTER TABLE public.correlation_rule ADD CONSTRAINT correlation_rule_side_check
    CHECK (side IN ('upstream', 'downstream') OR (side = 'same_system' AND type = 'related_to'));
ALTER TABLE public.correlation_rule DROP CONSTRAINT IF EXISTS correlation_rule_protocols_check;
ALTER TABLE public.correlation_rule ADD CONSTRAINT correlation_rule_protocols_check
    CHECK (side = 'same_system' OR cardinality(protocols) > 0);

-- linked_since is when a related_to rule, as it stands, was switched on: it
-- links the events received from then on to the ones before them.
ALTER TABLE public.correlation_rule ADD COLUMN IF NOT EXISTS linked_since timestamp with time zone NOT NULL DEFAULT now();

-- received_at is when the server wrote the event, by its own clock: ts is when
-- it happened, which may be a sender's clock. NULL is an event from before this
-- column, which no related_to rule links. The two statements are separate so
-- that no row is rewritten.
ALTER TABLE public.event ADD COLUMN IF NOT EXISTS received_at timestamp with time zone;
ALTER TABLE public.event ALTER COLUMN received_at SET DEFAULT now();

-- related_candidate is the events a related_to rule that is on could link, copied
-- from event by the server's matching pass so that landing an event costs no
-- index and no look at the rules. A row is kept no longer than the longest time
-- limit of those rules, and goes with its event, its alarm or its owner.
CREATE TABLE IF NOT EXISTS public.related_candidate (
    event_id bigint PRIMARY KEY REFERENCES public.event(id) ON DELETE CASCADE,
    received_at timestamp with time zone NOT NULL,
    event_type text NOT NULL,
    sample_key text NOT NULL DEFAULT '',
    effect text NOT NULL DEFAULT '',
    instance text NOT NULL DEFAULT '',
    component_id uuid REFERENCES public.component(id) ON DELETE CASCADE,
    system_id uuid REFERENCES public.system(id) ON DELETE CASCADE,
    alarm_id uuid REFERENCES public.alarm(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS related_candidate_received_idx ON public.related_candidate (received_at);
CREATE INDEX IF NOT EXISTS related_candidate_type_idx ON public.related_candidate (event_type, received_at);
CREATE INDEX IF NOT EXISTS related_candidate_key_idx ON public.related_candidate (sample_key, received_at);
CREATE INDEX IF NOT EXISTS related_candidate_component_type_idx ON public.related_candidate (component_id, event_type, received_at);
CREATE INDEX IF NOT EXISTS related_candidate_component_key_idx ON public.related_candidate (component_id, sample_key, received_at);
CREATE INDEX IF NOT EXISTS related_candidate_system_idx ON public.related_candidate (system_id, event_type, received_at);
CREATE INDEX IF NOT EXISTS related_candidate_alarm_idx ON public.related_candidate (alarm_id) WHERE alarm_id IS NOT NULL;

-- related_state is how far the matching pass has read: the version of the rules
-- it read by and the event id below which every row has been seen.
CREATE TABLE IF NOT EXISTS public.related_state (
    only_row boolean DEFAULT true PRIMARY KEY CONSTRAINT related_state_one_row CHECK (only_row),
    rules_version bigint NOT NULL,
    event_id bigint NOT NULL
);

-- A link a related_to rule made: event is the later of the two, or the one
-- the rule's event side names, and related the one it was linked to. A rule links
-- an event once. It goes when either event or alarm goes. The rule has no foreign
-- key: a link stays when its rule is changed or deleted, under the name it had.
-- is_after and gap are how good the choice is, so a later pass replaces it only
-- with a better one.
CREATE TABLE IF NOT EXISTS public.correlation_link (
    rule_id uuid NOT NULL,
    rule_name text NOT NULL,
    event_id bigint NOT NULL REFERENCES public.event(id) ON DELETE CASCADE,
    related_event_id bigint NOT NULL REFERENCES public.event(id) ON DELETE CASCADE,
    alarm_id uuid REFERENCES public.alarm(id) ON DELETE CASCADE,
    related_alarm_id uuid REFERENCES public.alarm(id) ON DELETE CASCADE,
    is_after boolean NOT NULL,
    gap interval NOT NULL,
    linked_at timestamp with time zone NOT NULL DEFAULT now(),
    owner_id uuid NOT NULL,
    related_owner_id uuid NOT NULL,
    PRIMARY KEY (rule_id, event_id)
);
CREATE INDEX IF NOT EXISTS correlation_link_event_idx ON public.correlation_link (event_id, related_event_id);
CREATE INDEX IF NOT EXISTS correlation_link_related_event_idx ON public.correlation_link (related_event_id, event_id);
CREATE INDEX IF NOT EXISTS correlation_link_alarm_idx ON public.correlation_link (alarm_id, related_event_id) WHERE alarm_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS correlation_link_related_alarm_idx ON public.correlation_link (related_alarm_id, event_id) WHERE related_alarm_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS correlation_link_event_owner_idx ON public.correlation_link (event_id, related_owner_id);
CREATE INDEX IF NOT EXISTS correlation_link_related_event_owner_idx ON public.correlation_link (related_event_id, owner_id);
CREATE INDEX IF NOT EXISTS correlation_link_alarm_owner_idx ON public.correlation_link (alarm_id, related_owner_id) WHERE alarm_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS correlation_link_related_alarm_owner_idx ON public.correlation_link (related_alarm_id, owner_id) WHERE related_alarm_id IS NOT NULL;

-- migrate:down

DROP TABLE IF EXISTS public.correlation_link;
DROP TABLE IF EXISTS public.related_state;
DROP TABLE IF EXISTS public.related_candidate;
ALTER TABLE public.event DROP COLUMN IF EXISTS received_at;
ALTER TABLE public.correlation_rule DROP COLUMN IF EXISTS linked_since;
DELETE FROM public.correlation_rule WHERE type = 'related_to';
ALTER TABLE public.correlation_rule DROP CONSTRAINT IF EXISTS correlation_rule_protocols_check;
ALTER TABLE public.correlation_rule ADD CONSTRAINT correlation_rule_protocols_check CHECK (cardinality(protocols) > 0);
ALTER TABLE public.correlation_rule DROP CONSTRAINT IF EXISTS correlation_rule_side_check;
ALTER TABLE public.correlation_rule ADD CONSTRAINT correlation_rule_side_check CHECK (side IN ('upstream', 'downstream'));
ALTER TABLE public.correlation_rule DROP CONSTRAINT IF EXISTS correlation_rule_type_check;
ALTER TABLE public.correlation_rule ADD CONSTRAINT correlation_rule_type_check CHECK (type IN ('caused_by'));
