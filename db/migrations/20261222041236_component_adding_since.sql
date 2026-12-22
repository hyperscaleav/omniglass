-- migrate:up
-- A component the Add a component page made and has not finished yet (#3546,
-- ADR-3546): when the page started it. Null is a finished component, which is
-- every row that existed before this. The server's sweep removes a row still
-- marked after a set time, with its endpoints, so a closed tab leaves nothing.
alter table component add column if not exists adding_since timestamptz;

-- The sweep reads only the marked rows, which are few and short-lived.
create index if not exists component_adding_since_idx on component (adding_since) where adding_since is not null;

-- migrate:down
drop index if exists component_adding_since_idx;
alter table component drop column if exists adding_since;
