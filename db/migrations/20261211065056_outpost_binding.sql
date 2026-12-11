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

-- The one resolver (#3514), in two views. component_placement gives each
-- component the collector its bindings set and where that came from, in this
-- order: the deepest binding up its component tree, else the deepest binding up
-- the location tree from its location, else the platform binding, else the
-- server. endpoint_placement is that for each endpoint, with the endpoint's own
-- pin (an outpost, or the server) ahead of every binding. Both are worked out
-- on every read from the bindings; nothing is stored on the endpoint or the
-- component.
--
-- outpost_id is the collector: an outpost's id, or null for the server. A push
-- endpoint (a webhook) is never placed; the routing helpers leave it out by its
-- transport, as before. source_kind is pin, component, location, platform or
-- default; the source ids name the component or location the winning binding
-- sits on. Each band walks down from the bindings, so the cost follows the
-- bound subtrees, and with nothing bound it is nothing.
create or replace view component_placement as
with recursive
loc_cover(location_id, binding_id, depth) as (
    select b.location_id, b.id, 0 from outpost_binding b where b.owner_kind = 'location'
    union all
    select l.id, lc.binding_id, lc.depth + 1 from loc_cover lc join location l on l.parent_id = lc.location_id
) cycle location_id set loc_cyc using loc_path,
comp_cover(component_id, binding_id, depth) as (
    select b.component_id, b.id, 0 from outpost_binding b where b.owner_kind = 'component'
    union all
    select c.id, cc.binding_id, cc.depth + 1 from comp_cover cc join component c on c.parent_id = cc.component_id
) cycle component_id set comp_cyc using comp_path,
by_component as (
    select distinct on (component_id) component_id, binding_id from comp_cover order by component_id, depth
),
by_location as (
    select distinct on (c.id) c.id as component_id, lc.binding_id
    from loc_cover lc join component c on c.location_id = lc.location_id
    order by c.id, lc.depth
),
platform_binding as (
    select id as binding_id from outpost_binding where owner_kind = 'platform'
)
select c.id as component_id,
       w.outpost_id,
       case when bc.binding_id is not null then 'component'
            when bl.binding_id is not null then 'location'
            when pb.binding_id is not null then 'platform'
            else 'default' end as source_kind,
       w.component_id as source_component_id,
       w.location_id as source_location_id
from component c
left join by_component bc on bc.component_id = c.id
left join by_location bl on bl.component_id = c.id and bc.binding_id is null
left join platform_binding pb on bc.binding_id is null and bl.binding_id is null
left join outpost_binding w on w.id = coalesce(bc.binding_id, bl.binding_id, pb.binding_id);

create or replace view endpoint_placement as
select e.id as endpoint_id,
       case when e.pinned_to_server or e.outpost_id is not null then e.outpost_id
            when cp.component_id is not null then cp.outpost_id else pb.outpost_id end as outpost_id,
       case when e.pinned_to_server or e.outpost_id is not null then 'pin'
            else coalesce(cp.source_kind, case when pb.id is not null then 'platform' else 'default' end) end as source_kind,
       case when e.pinned_to_server or e.outpost_id is not null then null else cp.source_component_id end as source_component_id,
       case when e.pinned_to_server or e.outpost_id is not null then null else cp.source_location_id end as source_location_id
from endpoint e
left join component_placement cp on cp.component_id = e.component
left join outpost_binding pb on pb.owner_kind = 'platform' and cp.component_id is null;

-- migrate:down
drop view if exists endpoint_placement;
drop view if exists component_placement;
drop table if exists outpost_binding;
