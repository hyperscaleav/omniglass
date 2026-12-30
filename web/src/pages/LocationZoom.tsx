import { Show, createEffect, createMemo } from "solid-js";
import { useLocation, useParams } from "@solidjs/router";
import { useNavigate } from "../lib/base";
import { pass } from "../lib/leave_guard";
import { useRead } from "../lib/read";
import Page from "../components/Page";
import DetailGate from "../components/DetailGate";
import LocationDetail from "../components/LocationDetail";
import BladeStack from "../components/BladeStack";
import { BladesContext, createBladeController } from "../lib/blades";
import { fleetRegistry } from "../lib/fleetBlades";
import { fleetViewQuery, locationIndex } from "../lib/fleet";
import { pathCrumbs, pathOf } from "../lib/location_path";
import { entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";

// A location's detail view (#635, #872). Its address opens it however many
// systems it holds (ADR-4129): it says what is in this place and is where the
// place is configured. The page is the address (the breadcrumb, the name
// resolution, the miss faces) around LocationDetail, the one body the fleet
// blade renders too (#2423).
export default function LocationZoom() {
  const params = useParams<{ id: string }>();
  const navigate = useNavigate();
  // The router's location, not the window's: on a client-side navigation the
  // window's query lags the route being rendered (#932).
  const route = useLocation();
  const id = () => params.id;
  const blades = createBladeController();

  const view = useRead(fleetViewQuery);

  const location = createMemo(() => (view.data ? locationIndex(view.data).get(id()) : undefined));
  // A name-shaped address resolves to the uuid, query kept (#759's rule).
  // Only an unambiguous name resolves: names scope to placement, so a bare
  // name can legally be two rows.
  createEffect(
    () => {
      if (!view.data || location()) return undefined;
      const matches = (view.data.locations ?? []).filter((l) => l.name === id());
      return matches.length === 1 ? matches[0].id : undefined;
    },
    (uuid) => {
      // The same page under its own address, so not a leave (#4181).
      if (uuid) pass(() => navigate(`/locations/${uuid}${route.search}`, { replace: true }));
    },
  );
  const crumbs = createMemo(() => {
    if (!view.data) return [];
    // The path ends at the parent: the location itself is the page title.
    return [
      // Back up lands where you were: the outline opened down to this row.
      { key: "explore", label: "Explore", href: `/explore?node=${encodeURIComponent(id())}` },
      ...pathCrumbs(pathOf(view.data, { location: id() }).slice(0, -1)),
    ];
  });

  // A miss is judged only once the fleet view is current: the create
  // handoff lands here while the cached view predates the new row.
  const ambiguous = () => !!view.data && !view.isFetching && !location() && (view.data.locations ?? []).filter((x) => x.name === id()).length > 1;
  const missing = () => !!view.data && !view.isFetching && !location() && !ambiguous();

  return (
    <BladesContext value={blades}>
      <Page title={location() ? entityLabel(location()!) : "Location"} name={location()?.name} trail={crumbs()} kind={{ key: "locations", label: "Locations", href: "/locations" }}>
        <DetailGate
          noun="location"
          missing={missing()}
          ambiguous={ambiguous()}
          pending={view.isPending}
          // With the location on screen, its own body reports the failed read.
          error={view.isError && !location() ? describeError(view.error) : null}
          loaded={!!view.data}
          retrying={view.isFetching}
          onRetry={() => void view.refetch()}
        >
          {/* Keyed on the id: another location is another body (#854). */}
          <Show when={location()?.id} keyed>{(lid) => <LocationDetail id={lid} host="page" />}</Show>
        </DetailGate>
      </Page>
      <BladeStack controller={blades} registry={fleetRegistry} />
    </BladesContext>
  );
}
