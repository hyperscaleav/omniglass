import { Show, createEffect, createMemo } from "solid-js";
import { useLocation, useParams } from "@solidjs/router";
import { useNavigate } from "../lib/base";
import { pass } from "../lib/leave_guard";
import { useRead } from "../lib/read";
import Page from "../components/Page";
import DetailGate from "../components/DetailGate";
import BladeStack from "../components/BladeStack";
import SystemDetail from "../components/SystemDetail";
import { BladesContext, createBladeController } from "../lib/blades";
import { fleetRegistry } from "../lib/fleetBlades";
import { fleetViewQuery } from "../lib/fleet";
import { entityLabel } from "../lib/entities";
import { systemAddress, systemOwnName } from "../lib/system_name";
import SystemName from "../components/SystemName";
import { systemsAtLocation } from "../lib/detail";
import { pathCrumbs, systemTrail } from "../lib/location_path";
import { describeError } from "../lib/format";

// The system's detail page (#636, reoriented in #872): the page is the
// address (the breadcrumb, a name-shaped address resolving to the uuid, the
// miss and ambiguity faces) around SystemDetail, the one body the fleet blade
// renders too (#2423). Systems are the unit Omniglass monitors, so a sole
// system's page is titled by its name with its location's label beside it as
// the address, and its path ends at the location's parent, so the room is
// named once. The page owns a blade stack,
// so every member the body opens stacks here.
export default function SystemZoom() {
  const params = useParams<{ id: string }>();
  const navigate = useNavigate();
  // The router's location, not the window's: on a client-side navigation the
  // window's query lags the route being rendered (#932).
  const route = useLocation();
  const id = () => params.id;
  const blades = createBladeController();

  const view = useRead(fleetViewQuery);
  const system = createMemo(() => (view.data?.systems ?? []).find((s) => s.id === id()));

  // A name-shaped address resolves to the uuid, query kept (#759's rule).
  createEffect(
    () => {
      if (!view.data || system()) return undefined;
      const matches = (view.data.systems ?? []).filter((s) => s.name === id());
      return matches.length === 1 ? matches[0].id : undefined;
    },
    (uuid) => {
      // The same page under its own address, so not a leave (#4181).
      if (uuid) pass(() => navigate(`/systems/${uuid}${route.search}`, { replace: true }));
    },
  );

  const locationId = () => system()?.location ?? null;
  const location = createMemo(() => (locationId() ? (view.data?.locations ?? []).find((l) => l.id === locationId()) : undefined));
  // The only system at a location is titled by its name (what a company calls
  // the room) with the location's label beside it as the address (#2757), and
  // the path ends at the location's parent so the location is named once there.
  // The Location card below links to the location's own page (ADR-4129). Where
  // several systems share the location, each is titled by its name alone and
  // the path keeps the location.
  const sole = createMemo(() => (view.data && locationId() ? systemsAtLocation(view.data, locationId()!).length === 1 : false));
  const address = () => (sole() && system() ? (systemAddress(system()!, location()) ?? systemOwnName(system()!, location())) : undefined);
  const title = () => (system() ? (address() ? <SystemName label={entityLabel(system()!)} address={address()} /> : entityLabel(system()!)) : "System");

  const crumbs = createMemo(() => [{ key: "explore", label: "Explore", href: `/explore?node=${encodeURIComponent(id())}` }, ...pathCrumbs(view.data ? systemTrail(view.data, id()) : [])]);

  // A miss is judged only once the fleet view is current: the create
  // handoff lands here while the cached view predates the new row.
  const ambiguous = () => !!view.data && !view.isFetching && !system() && (view.data.systems ?? []).filter((x) => x.name === id()).length > 1;
  const missing = () => !!view.data && !view.isFetching && !system() && !ambiguous();

  return (
    <BladesContext value={blades}>
    <Page title={title()} name={system()?.name} trail={crumbs()} kind={{ key: "systems", label: "Systems", href: "/systems" }}>
      <DetailGate
        noun="system"
        missing={missing()}
        ambiguous={ambiguous()}
        pending={view.isPending}
        error={view.error ? describeError(view.error) : null}
        loaded={!!view.data}
        retrying={view.isFetching}
        onRetry={() => void view.refetch()}
      >
        {/* Keyed on the id: another system is another body (#854). */}
        <Show when={system()?.id} keyed>{(sid) => <SystemDetail id={sid} host="page" />}</Show>
      </DetailGate>
    </Page>
    <BladeStack controller={blades} registry={fleetRegistry} />
    </BladesContext>
  );
}
