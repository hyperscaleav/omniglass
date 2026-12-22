-- migrate:up
-- Saving a component makes it real (#3881, ADR-3881): there is no hidden
-- "being added" state, so the mark 20261222041236 added goes. A row still
-- marked becomes a normal component, kept and listed like any other.
drop index if exists component_adding_since_idx;
alter table component drop column if exists adding_since;

-- migrate:down
alter table component add column if not exists adding_since timestamptz;
create index if not exists component_adding_since_idx on component (adding_since) where adding_since is not null;
