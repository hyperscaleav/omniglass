-- migrate:up

-- The last-observed stamp writes no WAL (#3127). At 3,000 systems the stamp
-- is the database's largest writer, and its WAL took the day's volume from
-- 61 to 108 GiB. An unlogged table, and its indexes, skip WAL. A crash empties
-- it, which is harmless: a read with no stamp reports no observed time, as for
-- a series never stamped, and the next poll that delivers each series stamps
-- it again. A streaming replica sees the table empty, which no reader needs.
-- Setting a table unlogged rewrites it under an exclusive lock; the table is
-- one row per series and small. Setting it again is a no-op.
ALTER TABLE IF EXISTS public.property_observed SET UNLOGGED;

-- migrate:down

ALTER TABLE IF EXISTS public.property_observed SET LOGGED;
