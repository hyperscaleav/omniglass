-- migrate:up
-- Placement is a cascaded value (#3514): an operator sets the outpost once for
-- the platform, a place or a component, and every endpoint under it uses that
-- outpost unless it says otherwise (its own pin). The binding is its own typed
-- table, owned on the cascade's exclusive arc. There is no system band, as for
-- secrets: a system is a set of parts, and each part is collected where it is.
-- At most one binding per owner. outpost_id is a real key to an outpost, and an
-- empty one means the server collects (the explicit answer, which beats a
-- binding above it).
--
-- Deleting an outpost deletes its bindings (on delete cascade), never turns
-- them into "the server": the endpoints below fall back to whatever resolves
-- above, as if the binding had never been made.
create table if not exists outpost_binding (
    id uuid primary key default uuidv7(),
    owner_kind text not null,
    component_id uuid references component(id) on delete cascade,
    location_id uuid references location(id) on delete cascade,
    outpost_id uuid references outpost(user_id) on delete cascade,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    constraint outpost_binding_owner_kind_check check (owner_kind in ('platform', 'location', 'component')),
    constraint outpost_binding_owner_arc check (
        (owner_kind = 'platform' and component_id is null and location_id is null)
        or (owner_kind = 'location' and location_id is not null and component_id is null)
        or (owner_kind = 'component' and component_id is not null and location_id is null))
);

create unique index if not exists outpost_binding_platform_key on outpost_binding (owner_kind) where owner_kind = 'platform';
create unique index if not exists outpost_binding_location_key on outpost_binding (location_id) where owner_kind = 'location';
create unique index if not exists outpost_binding_component_key on outpost_binding (component_id) where owner_kind = 'component';
create index if not exists outpost_binding_outpost_idx on outpost_binding (outpost_id) where outpost_id is not null;

-- The one resolver (#3514), in three views, each built on the one before.
-- location_placement gives each location the collector its bindings set and
-- where that came from: the deepest location binding at or above it, else the
-- platform binding, else the server. component_placement gives each component
-- the same, with its own component bindings (the deepest up its component tree)
-- ahead of its location's answer. endpoint_placement is that for each endpoint,
-- with the endpoint's own pin (an outpost, or the server) ahead of every
-- binding. All are worked out on every read from the bindings; nothing is
-- stored on the endpoint, the component or the location. A location read, a
-- component read and every routing query read these same views.
--
-- outpost_id is the collector: an outpost's id, or null for the server. A push
-- endpoint (a webhook) is never placed; the routing helpers leave it out by its
-- transport, as before. source_kind is pin, component, location, platform or
-- default; the source ids name the component or location the winning binding
-- sits on. Each band walks down from the bindings, so the cost follows the
-- bound subtrees, and with nothing bound it is nothing. The views use their own
-- alias names (px_...), so a caller's own aliases (c, e, i, d) never clash with
-- theirs in a query plan.
create or replace view location_placement as
with recursive
loc_cover(location_id, binding_id, depth) as (
    select px_b.location_id, px_b.id, 0 from outpost_binding px_b where px_b.owner_kind = 'location'
    union all
    select px_l.id, px_lc.binding_id, px_lc.depth + 1 from loc_cover px_lc join location px_l on px_l.parent_id = px_lc.location_id
) cycle location_id set loc_cyc using loc_path,
by_location as (
    select distinct on (location_id) location_id, binding_id from loc_cover order by location_id, depth
)
select px_l.id as location_id,
       px_w.outpost_id,
       case when px_bl.binding_id is not null then 'location'
            when px_pb.id is not null then 'platform'
            else 'default' end as source_kind,
       px_w.location_id as source_location_id
from location px_l
left join by_location px_bl on px_bl.location_id = px_l.id
left join outpost_binding px_pb on px_pb.owner_kind = 'platform' and px_bl.binding_id is null
left join outpost_binding px_w on px_w.id = coalesce(px_bl.binding_id, px_pb.id);

create or replace view component_placement as
with recursive
comp_cover(component_id, binding_id, depth) as (
    select px_b.component_id, px_b.id, 0 from outpost_binding px_b where px_b.owner_kind = 'component'
    union all
    select px_c.id, px_cc.binding_id, px_cc.depth + 1 from comp_cover px_cc join component px_c on px_c.parent_id = px_cc.component_id
) cycle component_id set comp_cyc using comp_path,
by_component as (
    select distinct on (component_id) component_id, binding_id from comp_cover order by component_id, depth
)
select px_c.id as component_id,
       case when px_bc.binding_id is not null then px_w.outpost_id
            when px_lp.location_id is not null then px_lp.outpost_id
            else px_pw.outpost_id end as outpost_id,
       case when px_bc.binding_id is not null then 'component'
            when px_lp.location_id is not null then px_lp.source_kind
            when px_pw.id is not null then 'platform'
            else 'default' end as source_kind,
       case when px_bc.binding_id is not null then px_w.component_id end as source_component_id,
       case when px_bc.binding_id is not null then null
            when px_lp.location_id is not null then px_lp.source_location_id end as source_location_id
from component px_c
left join by_component px_bc on px_bc.component_id = px_c.id
left join outpost_binding px_w on px_w.id = px_bc.binding_id
left join location_placement px_lp on px_lp.location_id = px_c.location_id and px_bc.binding_id is null
left join outpost_binding px_pw on px_pw.owner_kind = 'platform' and px_bc.binding_id is null and px_lp.location_id is null;

create or replace view endpoint_placement as
select px_e.id as endpoint_id,
       case when px_e.pinned_to_server or px_e.outpost_id is not null then px_e.outpost_id
            when px_cp.component_id is not null then px_cp.outpost_id else px_pb.outpost_id end as outpost_id,
       case when px_e.pinned_to_server or px_e.outpost_id is not null then 'pin'
            else coalesce(px_cp.source_kind, case when px_pb.id is not null then 'platform' else 'default' end) end as source_kind,
       case when px_e.pinned_to_server or px_e.outpost_id is not null then null else px_cp.source_component_id end as source_component_id,
       case when px_e.pinned_to_server or px_e.outpost_id is not null then null else px_cp.source_location_id end as source_location_id
from endpoint px_e
left join component_placement px_cp on px_cp.component_id = px_e.component
left join outpost_binding px_pb on px_pb.owner_kind = 'platform' and px_cp.component_id is null;

-- migrate:down
drop view if exists endpoint_placement;
drop view if exists component_placement;
drop view if exists location_placement;
drop table if exists outpost_binding;
