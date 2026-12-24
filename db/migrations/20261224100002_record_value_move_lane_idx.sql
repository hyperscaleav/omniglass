-- migrate:up

-- The next slice of a lane's moves is read in id order (#3820). Without the lane
-- at the head of an index, that read walked past every waiting move of the other
-- lanes, the rules moves of every approved link above all, which stay to the end.
CREATE INDEX IF NOT EXISTS record_value_move_lane_idx ON public.record_value_move (lane, id);

-- migrate:down

DROP INDEX IF EXISTS public.record_value_move_lane_idx;
