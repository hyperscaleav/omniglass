-- migrate:up
-- The server collects the endpoints no outpost holds (#3513). It runs the
-- outpost engine in its own process under one hidden outpost row, because the
-- engine and every telemetry table key on an outpost identity. built_in marks
-- that row. The row itself is boot seed, not a migration. The partial index
-- holds the rule that there is at most one.
alter table outpost add column if not exists built_in boolean not null default false;
-- A roll back and forward drops the column, so the flag is restored from the
-- reserved name (an operator cannot register it).
update outpost set built_in = true where name = '_server' and not built_in;
create unique index if not exists outpost_built_in_key on outpost (built_in) where built_in;

-- migrate:down
drop index if exists outpost_built_in_key;
alter table outpost drop column if exists built_in;
