-- migrate:up
-- Leases the server tier takes (ADR-0419 as amended, #3301): one row per named
-- lease, today the clock's singleton jobs. Who holds a lease is decided by one
-- statement judged by the database's own now(), never by comparing two hosts'
-- clocks. epoch is the fencing token: every taking of a lease increments it
-- and a release keeps it, so it only ever grows. A released lease has an empty
-- holder. ran_at and next_at are the job's last finish and next due time, kept
-- across holders so a missed interval coalesces to one run.
CREATE TABLE IF NOT EXISTS public.lease (
    name       text        PRIMARY KEY,
    holder     text        NOT NULL DEFAULT '',
    epoch      bigint      NOT NULL DEFAULT 0,
    expires_at timestamptz NOT NULL,
    ran_at     timestamptz,
    next_at    timestamptz
);

-- migrate:down
DROP TABLE IF EXISTS public.lease;
