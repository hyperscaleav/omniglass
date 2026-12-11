-- migrate:up
-- The server collects the endpoints no outpost holds (#3513). An endpoint with
-- no outpost is the server's while server collection is on, the same blank
-- outpost that already means "the server received this" for webhook data.
-- pinned_to_server holds an endpoint there on purpose, so it stays the
-- server's however placement later resolves. A pin and an outpost exclude each
-- other, and a push endpoint (a webhook) is hosted by the server and dials
-- nothing, so it takes no pin.
alter table endpoint add column if not exists pinned_to_server boolean not null default false;

do $$
begin
    if not exists (select 1 from pg_constraint where conname = 'endpoint_pinned_to_server_check') then
        alter table endpoint add constraint endpoint_pinned_to_server_check
            check (not pinned_to_server or (outpost_id is null and transport <> 'webhook'));
    end if;
end $$;

-- migrate:down
alter table endpoint drop constraint if exists endpoint_pinned_to_server_check;
alter table endpoint drop column if exists pinned_to_server;
