import { Show } from "solid-js";
import { Dynamic } from "@solidjs/web";

import { can, useMe } from "../lib/auth";
import { useRead } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import TagPills from "./TagPills";
import { resolveIcon } from "./icons";
import { useBlades } from "../lib/blades";
import { fleetViewQuery, ancestors, locationIndex } from "../lib/fleet";
import { locationsQuery } from "../lib/locations";
import { locationTypesQuery } from "../lib/location_types";
import { entityLabel } from "../lib/entities";
import { systemsAtLocation } from "../lib/detail";
import Tooltip from "./ui/Tooltip";
import { withBase } from "../lib/base";

// LocationCard (#872): a location as context. Systems are what Omniglass monitors;
// locations are folders and metadata about where, so a detail view shows its
// location as one compact card above the system rather than as a view of its
// own. It names the location's type in the catalog's words and its tags, and
// opens the location's own panel (its form, its Edit) without leaving the view.
//
// `showName` is off where the view is already titled by the location (a sole
// system's view), so the room is never named twice.
export default function LocationCard(props: {
  // Unset where the component has no location at all: the card still shows, reading None.
  locationId?: string;
  // The name of a location the reader may not open: the card names it as plain
  // text, with no link and nothing else of it (ADR-3869).
  plainName?: string;
  showName: boolean;
  contents?: string;
  // Where the location comes from, when that is worth saying: a component's own
  // placement, or its system's location standing in for one it does not have; the
  // same for a system inside another.
  provenance?: string;
  // The locations above it, for a host with no breadcrumb of its own (a drawer):
  // where it sits, the one fact the title does not already say.
  path?: boolean;
}) {
  const blades = useBlades();
  const me = useMe();
  const view = useRead(fleetViewQuery);
  const locations = useRead(locationsQuery);
  const types = useRead(locationTypesQuery);
  const location = () => (view.data?.locations ?? []).find((l) => l.id === props.locationId);
  const plain = () => !!props.plainName || !props.locationId;
  const type = () => (types.data ?? []).find((t) => t.name === location()?.location_type);
  const tags = () => (locations.data ?? []).find((l) => l.id === props.locationId)?.effective_tags ?? {};
  // A room holding one system IS that system: its own panel would only point
  // back at the system, and its form is Configure location, so no second panel
  // is offered for it (#872).
  const above = () => (view.data ? ancestors(props.locationId ?? "", locationIndex(view.data)).slice(0, -1).map((l) => entityLabel(l)) : []);
  const sole = () => (view.data ? systemsAtLocation(view.data, props.locationId ?? "").length === 1 : false);
  return (
    <Show when={!plain()} fallback={
      <section data-testid="location-card" class="flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-box border border-base-300 bg-base-200 px-4 py-2.5 text-sm">
        <Eyebrow label="Location" hint="Where this sits. A location is a folder and its facts; the system in it is what Omniglass monitors." />
        <Show when={props.plainName} fallback={<span data-testid="location-none" class="text-muted">None</span>}>
          {(name) => (
            <span class="flex min-w-0 items-center gap-2">
              <span class="flex-none text-faint"><Dynamic component={resolveIcon("map-pin")} size={16} /></span>
              <Tooltip as="span" data-testid="location-plain-name" class="min-w-0 truncate font-medium" content={name()}>{name()}</Tooltip>
            </span>
          )}
        </Show>
      </section>
    }>
    <Show when={location()}>
      {(p) => (
        <section data-testid="location-card" class="flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-box border border-base-300 bg-base-200 px-4 py-2.5 text-sm">
          <Eyebrow label="Location" hint="Where this sits. A location is a folder and its facts; the system in it is what Omniglass monitors." />
          <span class="flex min-w-0 items-center gap-2">
            <span class="flex-none text-faint"><Dynamic component={resolveIcon(type()?.icon || "map-pin")} size={16} /></span>
            <Show when={props.showName}>
              <a href={withBase(`/locations/${p().id}`)} class="truncate font-medium hover:underline">{entityLabel(p())}</a>
            </Show>
            <span data-testid="location-type" class="text-muted">{type() ? entityLabel(type()!) : p().location_type}</span>
          </span>
          <Show when={props.path && above().length > 0}>
            <Tooltip as="span" data-testid="location-path" class="min-w-0 truncate text-faint" content={above().join(" / ")}>{above().join(" / ")}</Tooltip>
          </Show>
          <Show when={props.contents}>
            <span class="text-faint">{"·"}</span>
            <span class="text-muted">{props.contents}</span>
          </Show>
          <Show when={props.provenance}>
            <span data-testid="location-provenance" class="rounded border border-base-content/15 px-1.5 text-[11px] leading-4 text-muted">{props.provenance}</span>
          </Show>
          <Show when={Object.keys(tags()).length > 0}><TagPills tags={tags()} wrap /></Show>
          <span class="flex-1" />
          {/* The location's own configuration (its properties and their cascade)
              is its Configure tab; a sole system's location would otherwise land
              on the system, so the card links there directly. */}
          <Show when={can(me.data, "location", "update")}>
            <a href={withBase(`/locations/${p().id}?tab=configure`)} class="text-sm text-base-content/70 hover:underline">Configure location</a>
          </Show>
          <Show when={!sole()}>
            <Button size="sm" intent="quiet" onClick={() => blades.push({ kind: "location", id: p().id })}>Location details</Button>
          </Show>
        </section>
      )}
    </Show>
    </Show>
  );
}
