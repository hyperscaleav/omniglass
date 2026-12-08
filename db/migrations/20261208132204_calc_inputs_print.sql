-- migrate:up

-- What a calc computation's inputs were (#3363, #3249): a hash of each input
-- series' newest sample time the reduce read, written with the state row. A
-- computation whose print differs moves inputs_changed_at even when its
-- newest input time did not move (a late, older sample on one input). A row
-- written before this column reads null.
ALTER TABLE public.component_calc_rule_state ADD COLUMN IF NOT EXISTS inputs_print text;
ALTER TABLE public.system_calc_rule_state ADD COLUMN IF NOT EXISTS inputs_print text;

-- migrate:down

ALTER TABLE public.system_calc_rule_state DROP COLUMN IF EXISTS inputs_print;
ALTER TABLE public.component_calc_rule_state DROP COLUMN IF EXISTS inputs_print;
