-- migrate:up

-- A value is also gone when the endpoint that read it is deleted, or its driver no
-- longer reads it (#4547). The write that does that has the owners' rules look
-- again (record_value_move, the 'rules' lane), and says why, which the alarm that
-- clears carries. Both are null on a row a link or a service wrote.
ALTER TABLE public.record_value_move ADD COLUMN IF NOT EXISTS gone_reason text;
ALTER TABLE public.record_value_move ADD COLUMN IF NOT EXISTS gone_detail text;

-- migrate:down

ALTER TABLE public.record_value_move DROP COLUMN IF EXISTS gone_detail;
ALTER TABLE public.record_value_move DROP COLUMN IF EXISTS gone_reason;
