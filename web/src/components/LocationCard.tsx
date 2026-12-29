import { Show } from "solid-js";
import { Dynamic } from "@solidjs/web";

import { can, useMe } from "../lib/auth";
import { useRead } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import TagPills from "./TagPills";
import { resolveIcon } from "./icons";
import { useBlades } from "../lib/blades";
import { fleetViewQuery } from "../lib/fleet";
import { locationsQuery } from "../lib/locations";
import { locationTypesQuery } from "../lib/location_types";
import { entityLabel } from "../lib/entities";
import LocationPath from "./LocationPath";
import type { PathStep } from "../lib/location_path";
import { withBase } from "../lib/base";

// LocationCard (#872): a location as context above a system or a component. It
// names the location, linked to its own page (ADR-4129), its type in the
// catalog's words and its tags, and opens the location's own panel without
// leaving the view.
export default function LocationCard(props: {
  // Every location above, the one it sits at last (lib/location_path). None at all is a
  // thing with no location: the card still shows, reading None.
  steps: PathStep[];
  // The location it sits at, where the reader may open it. Without it the card
  // is the path alone, each location its name and nothing else (ADR-3888).
  locationId?: string;
  contents?: string;
  // Where the location comes from, when that is worth saying: a component's own
  // placement, or its system's location standing in for one it does not have; the
  // same for a system inside another.
  provenance?: string;
  // Names the locations above one the reader may open, for a host with no
  // breadcrumb of its own (a side panel).
  path?: boolean;
}) {
  const blades = useBlades();
  const me = useMe();
  const view = useRead(fleetViewQuery);
  const locations = useRead(locationsQuery);
  const types = useRead(locationTypesQuery);
  const location = () => (view.data?.locations ?? []).find((l) => l.id === props.locationId);
  const type = () => (types.data ?? []).find((t) => t.name === location()?.location_type);
  const tags = () => (locations.data ?? []).find((l) => l.id === props.locationId)?.effective_tags ?? {};
  const provenance = () => <span data-testid="location-provenance" class="rounded border border-base-content/15 px-1.5 text-[11px] leading-4 text-muted">{props.provenance}</span>;
  return (
    <Show when={props.locationId} fallback={
      <section data-testid="location-card" class="flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-box border border-base-300 bg-base-200 px-4 py-2.5 text-sm">
        <Eyebrow label="Location" hint="Where this sits. A location is a folder and its facts; the system in it is what Omniglass monitors." />
        <Show when={props.steps.length > 0} fallback={<span data-testid="location-none" class="text-muted">None</span>}>
          <span class="flex min-w-0 items-center gap-2">
            <span class="flex-none text-faint"><Dynamic component={resolveIcon("map-pin")} size={16} /></span>
            <LocationPath steps={props.steps} data-testid="location-path" class="font-medium" />
          </span>
          <Show when={props.provenance}>{provenance()}</Show>
        </Show>
      </section>
    }>
    <Show when={location()}>
      {(p) => (
        <section data-testid="location-card" class="flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-box border border-base-300 bg-base-200 px-4 py-2.5 text-sm">
          <Eyebrow label="Location" hint="Where this sits. A location is a folder and its facts; the system in it is what Omniglass monitors." />
          <span class="flex min-w-0 items-center gap-2">
            <span class="flex-none text-faint"><Dynamic component={resolveIcon(type()?.icon || "map-pin")} size={16} /></span>
            <a href={withBase(`/locations/${p().id}`)} class="truncate font-medium hover:underline">{entityLabel(p())}</a>
            <span data-testid="location-type" class="text-muted">{type() ? entityLabel(type()!) : p().location_type}</span>
          </span>
          <Show when={props.path && props.steps.length > 1}>
            <LocationPath steps={props.steps.slice(0, -1)} data-testid="location-path" />
          </Show>
          <Show when={props.contents}>
            <span class="text-faint">{"·"}</span>
            <span class="text-muted">{props.contents}</span>
          </Show>
          <Show when={props.provenance}>{provenance()}</Show>
          <Show when={Object.keys(tags()).length > 0}><TagPills tags={tags()} wrap /></Show>
          <span class="flex-1" />
          {/* The location's own configuration (its properties and their cascade)
              is its Configure tab. */}
          <Show when={can(me.data, "location", "update")}>
            <a href={withBase(`/locations/${p().id}?tab=configure`)} class="text-sm text-base-content/70 hover:underline">Configure location</a>
          </Show>
          <Button reads size="sm" intent="quiet" onClick={() => blades.push({ kind: "location", id: p().id })}>Location details</Button>
        </section>
      )}
    </Show>
    </Show>
  );
}
