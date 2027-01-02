import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useRead } from "../lib/read";
import EntityLink from "./EntityLink";
import type { DrawerKind } from "../lib/drawer_address";
import type { Labelled } from "../lib/entities";
import { vendorsQuery } from "../lib/vendors";
import { driversQuery } from "../lib/drivers";
import { productsQuery } from "../lib/products";
import { componentTypesQuery } from "../lib/component_types";
import { standardsQuery } from "../lib/standards";
import { systemTypesQuery } from "../lib/system_types";
import { locationTypesQuery } from "../lib/location_types";
import { severityLevelsQuery } from "../lib/severity";
import { schedulesQuery } from "../lib/schedule";
import { notificationTypesQuery } from "../lib/notification_types";
import { eventRulesQuery } from "../lib/event_rules";
import { calcRulesQuery } from "../lib/calc_rules";
import { actionRulesQuery } from "../lib/action_rules";
import { correlationRulesQuery } from "../lib/correlation_rules";
import { metricTypesQuery } from "../lib/metric_types";
import { propertiesQuery } from "../lib/properties";
import { eventTypesQuery } from "../lib/event_types";
import { commandTypesQuery } from "../lib/command_types";
import { notificationTargetsQuery } from "../lib/notification_targets";

// CatalogRef is a catalog drawer's reference to another catalog row (#2430): the
// stored handle, as a link that opens the row, reading as the row's label when the
// catalog is in hand and as the handle until it is. It shares the page pickers'
// query keys, so the catalog is usually already cached. Nothing here is a hand-built
// href: it is EntityLink, which is drawerHref.
//
// A kind the registry does not list (a user, a role, a secret: lists an operator may
// not read) links by its handle alone.
// match narrows a catalog two kinds share to the kind's own rows: the calc
// rule list carries both tiers, and a name may be held in each.
type Catalog = { read: (() => Promise<Labelled[]>) & { keyFor: () => string }; match?: (r: Labelled) => boolean };
const tierOf = (tier: string) => (r: Labelled) => (r as Labelled & { owner_kind?: string }).owner_kind === tier;

const noCatalog = Object.assign(async (): Promise<Labelled[]> => [], { keyFor: () => "catalog-ref" });

const CATALOGS: Partial<Record<DrawerKind, Catalog>> = {
  vendor: { read: vendorsQuery },
  driver: { read: driversQuery },
  product: { read: productsQuery },
  component_type: { read: componentTypesQuery },
  standard: { read: standardsQuery },
  system_type: { read: systemTypesQuery },
  location_type: { read: locationTypesQuery },
  severity_level: { read: severityLevelsQuery },
  schedule: { read: schedulesQuery },
  notification_type: { read: notificationTypesQuery },
  event_rule: { read: eventRulesQuery },
  calc_rule: { read: calcRulesQuery, match: tierOf("component") },
  system_calc_rule: { read: calcRulesQuery, match: tierOf("system") },
  action_rule: { read: actionRulesQuery },
  correlation_rule: { read: correlationRulesQuery },
  metric: { read: metricTypesQuery },
  property: { read: propertiesQuery },
  command_type: { read: commandTypesQuery },
  event_type: { read: eventTypesQuery },
  notification_target: { read: notificationTargetsQuery },
};

export default function CatalogRef(props: { kind: DrawerKind; name: string | undefined | null }): JSX.Element {
  const catalog = CATALOGS[props.kind];
  const rows = useRead(catalog?.read ?? noCatalog, () => !!catalog && ([] as const));
  const row = () => (rows.data ?? []).find((r) => r.name === props.name && (catalog?.match?.(r) ?? true));
  return (
    <Show when={props.name}>
      <Show when={row()} fallback={<EntityLink kind={props.kind} address={props.name!} />}>
        {(r) => <EntityLink kind={props.kind} entity={r()} />}
      </Show>
    </Show>
  );
}

// KeyRef links a sample key whose lane the caller does not know (a calc rule's
// input names a key, not a lane): a metric when the metric catalog has it, else a
// property when that has it. A key neither catalog holds yet (the catalogs still
// loading, or a key since deleted) reads as plain text rather than a link to nothing.
export function KeyRef(props: { name: string }): JSX.Element {
  const metrics = useRead(metricTypesQuery);
  const properties = useRead(propertiesQuery);
  const kind = (): DrawerKind | undefined =>
    (metrics.data ?? []).some((m) => m.name === props.name) ? "metric" : (properties.data ?? []).some((x) => x.name === props.name) ? "property" : undefined;
  return (
    <Show when={kind()} fallback={<span class="font-data">{props.name}</span>}>
      {(k) => <CatalogRef kind={k()} name={props.name} />}
    </Show>
  );
}
