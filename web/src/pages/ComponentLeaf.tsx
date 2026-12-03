import { For, Show, createEffect, createMemo } from "solid-js";
import { useLocation, useNavigate, useParams } from "@solidjs/router";
import { useQuery } from "@tanstack/solid-query";
import Page from "../components/Page";
import BladeStack from "../components/BladeStack";
import DetailGate from "../components/DetailGate";
import TemplateNotice from "../components/TemplateNotice";
import ComponentDetail from "../components/ComponentDetail";
import { BladesContext, createBladeController } from "../lib/blades";
import { fleetRegistry } from "../lib/fleetBlades";
import { FLEET_VIEW_KEY, fleetView } from "../lib/fleet";
import { COMPONENTS_KEY, listComponents, type Component as FleetComponent } from "../lib/components";
import { componentSystemsKey, componentSystems } from "../lib/members";
import { membershipRows } from "../lib/component_leaf";
import { entityLabel } from "../lib/entities";
import { FleetLink } from "../components/EntityLink";
import { locationPath } from "../lib/detail";
import { describeError } from "../lib/format";

// The component's detail page (#637, reoriented in #872): the page is the
// address (the breadcrumb, a name-shaped address resolving to the uuid, the
// miss and ambiguity faces) around ComponentDetail, the one body the fleet
// blade renders too (#2423). The page owns a blade stack, so the body's
// nested opens (a system it serves, an endpoint) stack here.
export default function ComponentLeaf() {
  const params = useParams<{ id: string }>();
  const navigate = useNavigate();
  // The router's location, not the window's: on a client-side navigation the
  // window's query lags the route being rendered (#932).
  const location = useLocation();
  const id = () => params.id;
  const blades = createBladeController();

  const view = useQuery(() => ({ queryKey: FLEET_VIEW_KEY, queryFn: fleetView }));
  const components = useQuery(() => ({ queryKey: COMPONENTS_KEY, queryFn: listComponents }));

  const component = createMemo<FleetComponent | undefined>(() => {
    const all = components.data ?? [];
    const byId = all.find((c) => c.id === id());
    if (byId) return byId;
    const byName = all.filter((c) => c.name === id());
    return byName.length === 1 ? byName[0] : undefined;
  });

  // The leaf is addressed by uuid; a name-shaped address resolves through the
  // component list when unique, keeping the param (#759's rule).
  createEffect(() => {
    if (!components.data) return;
    const c = component();
    if (c && c.id !== id()) navigate(`/components/${c.id}${location.search}`, { replace: true });
  });

  // The path: the component's location, or its primary system's standing in.
  const memberships = useQuery(() => ({
    queryKey: componentSystemsKey(component()?.id ?? id()),
    queryFn: () => componentSystems(component()?.id ?? id()),
    enabled: !!component(),
  }));
  const rows = createMemo(() => (view.data && memberships.data ? membershipRows(memberships.data, view.data) : []));
  const primary = createMemo(() => rows().find((r) => r.primary) ?? rows()[0]);
  const locationId = () => {
    const sid = primary()?.systemId;
    // A location withheld from this reader is still its own: no stand-in (#3040).
    if (component()?.location_withheld) return null;
    return component()?.location_id ?? (sid ? (view.data?.systems ?? []).find((s) => s.id === sid)?.location ?? null : null);
  };
  // Line 2 is the Explore back link then the location path; the primary system rides line 1 beside the label.
  const crumbs = createMemo(() => (view.data ? [{ key: "explore", label: "Explore", href: `/explore?node=${encodeURIComponent(component()?.id ?? id())}` }, ...locationPath(view.data, locationId()).map((c) => ({ key: c.id, label: c.label, href: `/locations/${c.id}` }))] : []));
  const primarySystem = createMemo(() => {
    const s = (view.data?.systems ?? []).find((x) => x.id === primary()?.systemId);
    return s ? { key: s.id, label: entityLabel(s), href: `/systems/${s.id}` } : undefined;
  });

  const ambiguous = () => !!(view.data && components.data) && !component() && (components.data ?? []).filter((x) => x.name === id()).length > 1;
  // The components an ambiguous name could mean, each with the location it sits
  // at in that location's own words (its chain of labels), not the slug.
  const candidates = createMemo(() =>
    (components.data ?? [])
      .filter((x) => x.name === id())
      .map((x) => ({ ...x, location: view.data ? locationPath(view.data, x.location_id).map((c) => c.label).join(" / ") : undefined })),
  );
  const missing = () => !!(view.data && components.data) && !component() && !ambiguous();
  const failure = () => view.error ?? components.error;

  return (
    <BladesContext.Provider value={blades}>
    <Page title={component() ? entityLabel(component()!) : "Component"} name={component()?.name} trail={crumbs()} kind={{ key: "components", label: "Components", href: "/components" }} system={primarySystem()}>
      {/* A create from a template lands here with ?from= (#1329). */}
      <TemplateNotice />
      <DetailGate
        noun="component"
        missing={missing()}
        ambiguous={ambiguous()}
        candidates={
          <ul data-testid="ambiguous-candidates" class="flex flex-col gap-1 rounded-box border border-base-300 px-3 py-2 text-sm">
            <For each={candidates()}>{(c) => <li><FleetLink kind="component" row={c} /></li>}</For>
          </ul>
        }
        pending={view.isPending || components.isPending}
        error={failure() ? describeError(failure()) : null}
        retrying={view.isFetching || components.isFetching}
        onRetry={() => { void view.refetch(); void components.refetch(); }}
      >
        {/* Keyed on the id: another component is another body (#854). */}
        <Show when={component()?.id} keyed>{(cid) => <ComponentDetail id={cid} host="page" />}</Show>
      </DetailGate>
    </Page>
    <BladeStack controller={blades} registry={fleetRegistry} />
    </BladesContext.Provider>
  );
}
