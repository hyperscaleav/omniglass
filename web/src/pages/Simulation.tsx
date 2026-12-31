import { For, Show, createEffect, createMemo, createSignal, onCleanup } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import { useSearchParams } from "@solidjs/router";
import Page from "../components/Page";
import Button from "../components/Button";
import Drawer from "../components/Drawer";
import Eyebrow from "../components/Eyebrow";
import FieldRow from "../components/FieldRow";
import KVStacked from "../components/KVStacked";
import InfoTip from "../components/InfoTip";
import ListShell from "../components/ListShell";
import { IdentityCell } from "../components/IdentityCell";
import { NAME_MIN_W } from "../components/TreeList";
import SimComponentDrawer, { chooseDrawerTab, isDrawerTab } from "../components/SimComponentDrawer";
import SimFaultChip from "../components/SimFaultChip";
import SimFaultMenu from "../components/SimFaultMenu";
import AddSimSystemForm from "../components/AddSimSystemForm";
import AddComponentLink from "../components/AddComponentLink";
import { ChevronRight, FlaskConical, MapPin, Plus, RotateCcw, X } from "../components/icons";
import SimStatusBadge from "../components/SimStatusBadge";
import { activeFaults } from "../lib/simfaults";
import { useFormActions } from "../lib/formactions";
import { can, useMe } from "../lib/auth";
import { describeError, fmtCount, rel } from "../lib/format";
import { entityLabel } from "../lib/entities";
import { parseChips, type Chip, type FilterKey } from "../lib/predicate";
import { componentsQuery, type Component as FleetComponent } from "../lib/components";
import { fleetViewQuery, type FleetView } from "../lib/fleet";
import { componentPath, pathText, type PathStep } from "../lib/location_path";
import LocationPath from "../components/LocationPath";
import LocationSelect from "../components/LocationSelect";
import Picker, { PICKER_CLASS } from "../components/ui/Picker";
import {
  BLINK_MS,
  PAGE_POLL_MS,
  simulationQuery,
  simProfilesQuery,
  addSimComponent,
  connectedOutposts,
  productGroups,
  risenHits,
  simStatus,
  SIM_STATES,
  ownSimulations,
  totalHits,
  validateAddComponent,
  type AddComponentDraft,
  type AddSimSystemResult,
  type SimComponent,
  type SimOutpost,
} from "../lib/simulation";
import Truncate from "../components/ui/Truncate";
import { withBase } from "../lib/base";

// rowPath is where a component says it is: every location above it, or the one
// name on its row until the locations are read.
const rowPath = (view: FleetView | undefined, c: FleetComponent): PathStep[] => {
  const steps = componentPath(view, c, undefined);
  return steps.length > 0 || !c.location ? steps : [{ label: entityLabel({ name: c.location, label: c.location_label }) }];
};

// Simulation (#890): the simulated fleet, live. Per outpost a card that answers
// "is monitoring working": the simulator's link and what it may do (ports below
// 1024, NET_ADMIN for impairments). Under them one table of every simulated
// component, in the list shell every list page wears: a row per component with
// what has reached it, and a brief highlight when a hit lands on it. An Outpost
// column joins only when more than one outpost serves. A row opens the component's
// drawer (status, impairment, API surface). The one primary action adds a
// simulated component; beside it, quieter, adding a simulated system builds a
// whole system to a standard, a simulated component per staffed slot (#913). Its sidebar door shows only while a simulator is
// connected; this page renders an honest face either way.
//
// Rows iterate stable component ids, never the objects a poll hands back: a
// fresh read every second would otherwise rebuild every row, ending its
// highlight and its focus each time.
export default function Simulation(): JSX.Element {
  const me = useMe();
  const sim = useRead(simulationQuery, undefined, { refetchInterval: PAGE_POLL_MS, retry: false });
  const components = useRead(componentsQuery, () => can(me.data, "component", "read") && ([] as const));
  const byId = createMemo(() => new Map((components.data ?? []).map((c) => [c.id, c])));
  // Where each one is: the locations the reader may open, in one read for every
  // row, beside the ones a component's own row names for one they may not.
  const fleet = useRead(fleetViewQuery, () => can(me.data, "location", "read") && ([] as const));
  const pathById = createMemo(() => new Map((components.data ?? []).map((c) => [c.id, rowPath(fleet.data, c)])));

  const canAdd = () => can(me.data, "simulation", "update") && can(me.data, "component", "create") && can(me.data, "endpoint", "create");
  // Adding a system writes the system, its components and their endpoints; the
  // form reads the standards and system types its selects offer, and the server
  // reads the outpost and assigns the slots under system:read.
  const canAddSystem = () =>
    can(me.data, "simulation", "update") &&
    can(me.data, "system", "create") &&
    can(me.data, "system", "update") &&
    can(me.data, "component", "create") &&
    can(me.data, "endpoint", "create") &&
    can(me.data, "standard", "read") &&
    can(me.data, "system_type", "read") &&
    can(me.data, "system", "read") &&
    can(me.data, "outpost", "read");
  const [adding, setAdding] = createSignal(false);
  const [addingSystem, setAddingSystem] = createSignal(false);
  const [added, setAdded] = createSignal<AddSimSystemResult | null>(null);
  // The open drawer is the address's ?c=, so another page can link straight
  // to a simulated component (Platform health's device table, #1647).
  const [params, setParams] = useSearchParams();
  const open = () => (Array.isArray(params.c) ? params.c[0] : params.c) || null;
  const setOpen = (id: string | null) => setParams({ c: id ?? undefined });
  // A link may also name the drawer's tab (?tab=impairments): Platform health's
  // device link is there to impair the device, so it lands on that tab. It is a
  // one-shot hint: once applied it leaves the address, so a device opened later
  // follows the user's own tab and not the link's.
  const tabParam = () => {
    const t = Array.isArray(params.tab) ? params.tab[0] : params.tab;
    return isDrawerTab(t) ? t : null;
  };
  createEffect(
    () => [open(), tabParam()] as const,
    ([id, t]) => {
      if (!id || !t) return;
      chooseDrawerTab(t);
      setParams({ tab: undefined }, { replace: true });
    },
  );
  // The filter is the address's ?chips= too (#2462), beside ?c=, so a link
  // carries the view it was copied from: the same filter, the same open device.
  const chips = createMemo<Chip[]>(() => parseChips(Array.isArray(params.chips) ? params.chips[0] : params.chips));
  const setChips = (next: Chip[]) => setParams({ chips: next.length ? JSON.stringify(next) : undefined }, { replace: true });

  // The highlight: each poll's risen components get a token; a timer clears the
  // token it set, so a component hit again before its highlight ends keeps the
  // newer one.
  const seen = new Map<string, number>();
  const [blink, setBlink] = createSignal<ReadonlyMap<string, number>>(new Map());
  let seq = 0;
  const timers = new Set<ReturnType<typeof setTimeout>>();
  onCleanup(() => timers.forEach(clearTimeout));
  createEffect(() => sim.data, (d) => {
    if (!d) return;
    const risen = risenHits(seen, (d.outposts ?? []).flatMap((n) => n.components ?? []));
    if (!risen.length) return;
    const token = ++seq;
    setBlink((prev) => {
      const next = new Map(prev);
      for (const id of risen) next.set(id, token);
      return next;
    });
    const t = setTimeout(() => {
      timers.delete(t);
      setBlink((prev) => {
        const next = new Map(prev);
        for (const id of risen) if (next.get(id) === token) next.delete(id);
        return next;
      });
    }, BLINK_MS);
    timers.add(t);
  });

  const outpostNames = createMemo(() => (sim.data?.outposts ?? []).map((n) => n.outpost), { equals: sameList });
  const outpostBy = (name: string) => (sim.data?.outposts ?? []).find((n) => n.outpost === name);
  // Every simulated component by id, with the outpost that serves it; rebuilt on
  // each poll, read by the rows through their stable id.
  const rowBy = createMemo(() => {
    const m = new Map<string, SimRowData>();
    for (const n of sim.data?.outposts ?? []) for (const d of n.components ?? []) m.set(d.component_id, { outpost: n.outpost, sim: d });
    return m;
  });
  const canAddNow = () => canAdd() && connectedOutposts(sim.data).length > 0;
  const canAddSystemNow = () => canAddSystem() && connectedOutposts(sim.data).length > 0;
  const AddButton = () => (
    <>
      <AddComponentLink simulated label="Add and monitor a component" />
      <Show when={canAddSystem()}>
        <Button icon={Plus} disabled={!canAddSystemNow()} title={canAddSystemNow() ? undefined : "No simulator is connected"} onClick={() => setAddingSystem(true)}>
          Add simulated system
        </Button>
      </Show>
      <Show when={canAdd()}>
        <Button intent="action" icon={Plus} disabled={!canAddNow()} title={canAddNow() ? undefined : "No simulator is connected"} onClick={() => setAdding(true)}>
          Add simulated component
        </Button>
      </Show>
    </>
  );

  return (
    <Page title="Simulation">
      <Show when={sim.isPending}>
        <div class="flex flex-col gap-4" aria-busy="true">
          <div class="card border border-base-300 bg-base-200 p-4">
            <div class="skeleton mb-3 h-4 w-48" />
            <div class="skeleton h-10 w-full" />
          </div>
          <div class="card border border-base-300 bg-base-200 p-4">
            <div class="skeleton mb-4 h-8 w-full" />
            <For each={[0, 1, 2, 3, 4, 5]}>{() => <div class="skeleton mb-2 h-9 w-full" />}</For>
          </div>
        </div>
      </Show>

      <Show when={sim.error && !sim.data}>
        <div role="alert" class="alert alert-error alert-soft flex items-center justify-between">
          <span>Could not read the simulated fleet: {describeError(sim.error)}</span>
          <Button reads icon={RotateCcw} loading={sim.isFetching} onClick={() => void sim.refetch()}>Retry</Button>
        </div>
      </Show>

      <Show when={sim.error && sim.data}>
        <div role="alert" class="alert alert-warning alert-soft mb-4 text-sm" data-testid="sim-stale">
          <span>The last read failed ({describeError(sim.error)}); the fleet below is the last known state.</span>
        </div>
      </Show>

      <Show when={added()}>
        {(r) => <AddedNote result={r()} onDismiss={() => setAdded(null)} />}
      </Show>

      <Show when={sim.data && outpostNames().length === 0}>
        <EmptyState
          title="No simulator connected"
          hint="A simulated component is one whose product a simulator profile answers for: a loopback address that speaks HTTP, SNMP, SSH or Telnet like the real product, so collection, drivers and alarms run end to end with no hardware. Start a simulator beside an outpost and its components appear here."
          command="omniglass sim run --server <url> --name <outpost> --token <outpost-token>"
        />
      </Show>

      <Show when={sim.data && outpostNames().length > 0}>
        <div class="flex flex-col gap-4">
          <For each={outpostNames()}>
            {(name) => (
              <Show when={outpostBy(name)}>
                {(n) => <OutpostCard outpost={n()} />}
              </Show>
            )}
          </For>
          <Show
            when={rowBy().size > 0}
            fallback={
              <EmptyState
                title="No simulated components yet"
                hint="A simulated component is one whose product a simulator profile answers for: a loopback address that speaks HTTP, SNMP, SSH or Telnet like the real product, so collection, drivers and alarms run end to end with no hardware."
                action={<Show when={canAddNow() || canAddSystemNow()}><div class="flex items-center gap-2"><AddButton /></div></Show>}
              />
            }
          >
            <SimTable rowBy={rowBy()} byId={byId()} paths={pathById()} blink={blink()} showOutpost={outpostNames().length > 1} onOpen={setOpen} chips={chips} onChips={setChips} trailing={<AddButton />} />
          </Show>
        </div>
      </Show>

      <Drawer open={adding()} onClose={() => setAdding(false)} title="Add simulated component">
        <AddComponentForm outposts={connectedOutposts(sim.data)} close={() => setAdding(false)} />
      </Drawer>
      <Drawer open={addingSystem()} onClose={() => setAddingSystem(false)} title="Add simulated system">
        <AddSimSystemForm outposts={connectedOutposts(sim.data)} close={() => setAddingSystem(false)} onAdded={setAdded} />
      </Drawer>
      <SimComponentDrawer id={open()} onClose={() => setOpen(null)} />
    </Page>
  );
}

type SimRowData = { outpost: string; sim: SimComponent };

// AddedNote: what the last add-simulated-system created, until dismissed. The
// new components are already in the table below; this links the system they
// belong to and names the slots it was left short, each with why.
function AddedNote(props: { result: AddSimSystemResult; onDismiss: () => void }) {
  const n = () => (props.result.components ?? []).length;
  const short = () => props.result.unstaffed ?? [];
  return (
    <div role="status" class="alert alert-success alert-soft flex items-center justify-between text-sm" data-testid="sim-system-added">
      <span>
        Added simulated system{" "}
        <a href={withBase(`/systems/${props.result.system_id}`)} class="font-data font-semibold hover:underline">{props.result.system}</a> on{" "}
        <span class="font-data">{props.result.outpost}</span>: {n()} {n() === 1 ? "component" : "components"}
        <Show when={short().length > 0}>
          , short <span data-testid="sim-system-short">{short().map((r) => `${r.slot} (${r.reason ?? "nothing simulated fits"})`).join(", ")}</span>
        </Show>
        .
      </span>
      <Button reads square size="xs" icon={X} label="Dismiss" onClick={() => props.onDismiss()} />
    </div>
  );
}

function sameList(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((x, i) => x === b[i]);
}

function EmptyState(props: { title: string; hint: string; command?: string; action?: JSX.Element }) {
  return (
    <section class="card border border-base-300 bg-base-200" data-testid="sim-empty">
      <div class="card-body items-center gap-3 p-10 text-center">
        <span class="text-faint"><FlaskConical size={32} /></span>
        <div class="flex items-center gap-1.5">
          <h2 class="text-base font-semibold">{props.title}</h2>
          <InfoTip text={props.hint} label={props.title} />
        </div>
        <Show when={props.command}>
          <code class="rounded-field bg-base-100 px-3 py-1.5 font-data text-xs text-base-content/70">{props.command}</code>
        </Show>
        {props.action}
      </div>
    </section>
  );
}

const PILL_NEUTRAL = "badge badge-sm badge-ghost";
const PILL_WARN = "badge badge-sm badge-soft badge-warning";
const yesNo = (v: boolean) => (v ? "yes" : "no");

function OutpostCard(props: { outpost: SimOutpost }) {
  const n = () => props.outpost;
  const imp = () => n().impairments;
  return (
    <section class="card overflow-hidden border border-base-300 bg-base-200 p-0" data-testid="sim-outpost" data-outpost={n().outpost}>
      <div class="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-base-300 px-4 py-3 text-sm">
        <Eyebrow label="Outpost" hint="The outpost a simulator runs beside. It serves every simulated component whose endpoints sit on this outpost, and collection on the outpost polls them as it would real hardware." />
        <span class="font-data font-medium">{n().outpost}</span>
        <span class={n().connected ? PILL_NEUTRAL : PILL_WARN}>{n().connected ? "connected" : "disconnected"}</span>
        <span class="text-xs text-faint">last seen <span class="tnum">{rel(n().last_seen)}</span></span>
      </div>
      <div class="grid grid-cols-2 gap-x-6 gap-y-3 px-4 py-3 sm:grid-cols-3 lg:grid-cols-6">
        <KVStacked label="Hits" value={<span class="font-data tnum font-semibold" data-testid="outpost-hits">{fmtCount(totalHits(n()))}</span>} />
        <KVStacked label="Components" value={<span class="font-data tnum" data-testid="outpost-components">{ownSimulations(n()).length}</span>} />
        <Fact label="Low ports" hint="Whether the simulator may bind ports below 1024. When it may not, every port is lifted by the offset, and the seeded endpoints aim at the lifted ports.">
          {yesNo(n().capabilities.low_ports)}
        </Fact>
        <Fact label="Port offset" hint="Added to every port below 1024 the simulator cannot bind: SNMP 161 serves on 10161 at an offset of 10000.">
          <span class="font-data tnum">{n().capabilities.port_offset ? `+${n().capabilities.port_offset}` : "none"}</span>
        </Fact>
        <Fact label="NET_ADMIN" hint="The Linux capability the simulator needs to shape traffic. Without it, an impairment saves but does not apply.">
          {yesNo(n().capabilities.net_admin)}
        </Fact>
        <Fact label="Impairments" hint={imp().available ? "The simulator applies what an operator breaks on a component: unplugged, latency, jitter, loss, a rate limit." : (imp().reason ?? "The simulator cannot apply impairments.")}>
          <span class={imp().available ? PILL_NEUTRAL : PILL_WARN}>{imp().available ? "available" : "unavailable"}</span>
        </Fact>
      </div>
      <Show when={imp().error}>
        <div role="alert" class="alert alert-warning alert-soft mx-4 mb-3 text-sm"><span>Last impairment apply failed: {imp().error}</span></div>
      </Show>
    </section>
  );
}

// Fact: a KVStacked whose label carries its (i).
function Fact(props: { label: string; hint: string; children: JSX.Element }) {
  return (
    <div>
      <div class="mb-1.5"><Eyebrow label={props.label} hint={props.hint} /></div>
      <div class="text-sm">{props.children}</div>
    </div>
  );
}

// The table's columns past Name, with the widths Name's floor is added to (the
// list-table rule: table-fixed, every column but Name declares a width).
const COLS: { key: string; label: string; width: number; right?: boolean }[] = [
  { key: "outpost", label: "Outpost", width: 130 },
  { key: "product", label: "Product", width: 160 },
  { key: "address", label: "Address", width: 112 },
  { key: "status", label: "Status", width: 120 },
  { key: "faults", label: "Faults", width: 270 },
  { key: "hits", label: "Hits", width: 80, right: true },
  { key: "last", label: "Last hit", width: 132 },
];
const OPEN_W = 40;

// SimTable: every simulated component, one row each, in the list shell's card
// and filter. The rows are the component ids, so the shell's filter and the
// table's For hold strings that survive every poll; each cell reads the live
// row through rowBy.
function SimTable(props: {
  rowBy: Map<string, SimRowData>;
  byId: Map<string, FleetComponent>;
  paths: Map<string, PathStep[]>;
  blink: ReadonlyMap<string, number>;
  showOutpost: boolean;
  onOpen: (id: string) => void;
  chips: () => Chip[];
  onChips: (chips: Chip[]) => void;
  trailing: JSX.Element;
}) {
  const label = (id: string) => {
    const c = props.byId.get(id);
    return c ? entityLabel(c) : (props.rowBy.get(id)?.sim.component ?? id);
  };
  const location = (id: string) => pathText(props.paths.get(id) ?? []);
  const ids = createMemo(
    () => [...props.rowBy.keys()].sort((a, b) => label(a).localeCompare(label(b)) || location(a).localeCompare(location(b)) || a.localeCompare(b)),
    { equals: sameList },
  );
  const cols = () => COLS.filter((c) => c.key !== "outpost" || props.showOutpost);
  const minWidth = () => cols().reduce((s, c) => s + c.width, NAME_MIN_W + OPEN_W);
  const distinct = (rows: string[], get: (id: string) => string | undefined) => [...new Set(rows.map(get).filter((v): v is string => !!v))].sort();
  // The key bare typed text searches: everything an operator reads off a row.
  const everything = (id: string) => `${label(id)} ${props.rowBy.get(id)?.sim.component ?? ""} ${location(id)} ${props.byId.get(id)?.location ?? ""} ${props.rowBy.get(id)?.sim.product ?? ""} ${props.rowBy.get(id)?.sim.address ?? ""}`;
  const filterKeys = (): FilterKey<string>[] => [
    { key: "search", type: "string", hint: "substring", get: everything, values: () => [] },
    { key: "name", type: "string", hint: "substring", get: (id) => `${label(id)} ${props.rowBy.get(id)?.sim.component ?? ""}`, values: () => [] },
    { key: "location", type: "string", hint: "substring", get: (id) => [location(id), props.byId.get(id)?.location ?? ""], values: (rows) => distinct(rows, location) },
    { key: "product", type: "string", hint: "exact", get: (id) => props.rowBy.get(id)?.sim.product, values: (rows) => distinct(rows, (id) => props.rowBy.get(id)?.sim.product) },
    ...(props.showOutpost ? [{ key: "outpost", type: "string" as const, hint: "exact", get: (id: string) => props.rowBy.get(id)?.outpost, values: (rows: string[]) => distinct(rows, (id) => props.rowBy.get(id)?.outpost) }] : []),
    { key: "status", type: "string", hint: "exact", get: (id) => props.rowBy.get(id)?.sim.status, values: () => [...SIM_STATES] },
    { key: "impairment", type: "string", hint: "substring", get: (id) => impairmentText(props.rowBy.get(id)?.sim), values: () => ["unplugged", "not applied", "none"] },
    { key: "fault", type: "string", hint: "substring", get: (id) => faultText(props.rowBy.get(id)?.sim), values: () => ["none", "unplugged", "powered off"] },
  ];
  return (
    <ListShell filterKeys={filterKeys()} rows={ids()} chips={props.chips} onChips={props.onChips} live pageSize={PAGE_SIZE} placeholder="filter by name, location, product..." trailing={props.trailing}>
      {(filtered) => (
        <div class="overflow-x-auto">
          <table class="og-rows table table-fixed table-sm" style={{ "min-width": `${minWidth()}px` }} data-testid="sim-table">
            <colgroup>
              <col />
              <For each={cols()}>{(c) => <col style={{ width: `${c.width}px` }} />}</For>
              <col style={{ width: `${OPEN_W}px` }} />
            </colgroup>
            <thead>
              <tr>
                <th>Name</th>
                <For each={cols()}>{(c) => <th class={{ "text-right": !!c.right }}>{c.label}</th>}</For>
                <th />
              </tr>
            </thead>
            <tbody>
              <For
                each={filtered()}
                fallback={
                  <tr>
                    <td colspan={cols().length + 2} class="py-8 text-center text-faint">No simulated components match the filter.</td>
                  </tr>
                }
              >
                {(id) => (
                  <Show when={props.rowBy.get(id)}>
                    {(r) => <SimRow id={id} row={r()} component={props.byId.get(id)} steps={props.paths.get(id) ?? []} blink={props.blink.get(id)} showOutpost={props.showOutpost} onOpen={() => props.onOpen(id)} />}
                  </Show>
                )}
              </For>
            </tbody>
          </table>
        </div>
      )}
    </ListShell>
  );
}

// Rows shown a page at a time: two hundred rows is a scroll nobody reads, and
// the filter narrows it as it is typed (#2462).
const PAGE_SIZE = 50;

// What is wrong with a device, as the filter matches it: the chip's words, or "none".
const faultText = (d: SimComponent | undefined) => {
  const f = d ? activeFaults(d).map((x) => x.label).join(", ") : "";
  return f || "none";
};

// The impairment as the filter matches it: the chip's words and its
// not-applied note, or "none".
const impairmentText = (d: SimComponent | undefined) => {
  const i = d ? simStatus(d).impairment : undefined;
  return i ? `${i.summary}${i.applied ? "" : " not applied"}` : "none";
};

function SimRow(props: { id: string; row: SimRowData; component?: FleetComponent; steps: PathStep[]; blink?: number; showOutpost: boolean; onOpen: () => void }) {
  const d = () => props.row.sim;
  // The highlight is driven by its token, not a boolean: a second rise landing
  // inside the first highlight brings a new token, and the animation restarts
  // (class off, a forced reflow, class on) instead of being swallowed by a
  // class that never left.
  let el!: HTMLTableRowElement;
  createEffect(() => props.blink, (t, prev) => {
    if (t === undefined) {
      el.classList.remove("og-blink");
      return;
    }
    if (prev !== undefined && prev !== t) {
      el.classList.remove("og-blink");
      void el.offsetWidth;
    }
    el.classList.add("og-blink");
  });
  return (
    <tr
      ref={el}
      data-testid="sim-row"
      data-component={props.id}
      class="group cursor-pointer hover:bg-base-content/5 focus-visible:bg-base-content/5 focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-primary"
      role="button"
      tabindex={0}
      onClick={() => props.onOpen()}
      onKeyDown={(e) => {
        if ((e.key === "Enter" || e.key === " ") && e.currentTarget === e.target) {
          e.preventDefault();
          props.onOpen();
        }
      }}
    >
      <td>
        <span class="flex min-w-0 flex-col">
          <IdentityCell entity={props.component ?? { name: d().component }} />
          <Show when={props.steps.length > 0}>
            <span class="flex min-w-0 items-center gap-1 pb-0.5 text-[11px] text-faint">
              <MapPin size={11} />
              <LocationPath steps={props.steps} oneLine data-testid="sim-location" />
            </span>
          </Show>
        </span>
      </td>
      <Show when={props.showOutpost}>
        <td class="truncate font-data text-xs">{props.row.outpost}</td>
      </Show>
      <td class="font-data text-xs text-base-content/70"><Truncate text={d().product} /></td>
      <td class="font-data text-xs">{d().address}</td>
      <td class="py-1.5">
        <SimStatusBadge sim={d()} chip={false} />
      </td>
      {/* The fault chip and its menu: clicks here are not a click on the row, and Enter or Space here does not open it. Other keys, like Ctrl-K, pass on. */}
      <td class="py-1.5" onClick={(e) => e.stopPropagation()} onKeyDown={(e) => { if (e.key === "Enter" || e.key === " ") e.stopPropagation(); }}>
        <span class="flex min-w-0 items-center gap-1.5">
          <SimFaultChip componentId={props.id} sim={d()} name={props.component?.name ?? d().component} />
          <span class="ml-auto flex-none"><SimFaultMenu componentId={props.id} sim={d()} name={props.component?.name ?? d().component} /></span>
        </span>
      </td>
      <td class="text-right font-data tnum text-sm font-semibold" data-testid="row-hits">{fmtCount(d().hits)}</td>
      <td class="text-xs">
        <Show when={d().last_hit_at} fallback={<span class="text-faint">none yet</span>}>
          <span class="tnum text-base-content/70">{rel(d().last_hit_at!)}</span>
          <Show when={d().last_protocol}>
            <span class="ml-1.5 font-data text-faint">{d().last_protocol}</span>
          </Show>
        </Show>
      </td>
      <td class="text-faint"><ChevronRight size={15} /></td>
    </tr>
  );
}

// AddComponentForm: the add-simulated-component form the Drawer hosts. The server
// picks the address (the lowest free one in the simulated block) and the
// endpoint the collector reaches it through; the operator chooses where it is
// served, what it is, and its name.
function AddComponentForm(props: { outposts: string[]; close: () => void }) {
  const me = useMe();
  // Placing is optional, so a user who cannot read locations adds unplaced components
  // and is never shown (or sent for) a list it would be refused.
  const canReadLocations = () => can(me.data, "location", "read");
  const profiles = useRead(simProfilesQuery);
  const [draft, setDraft] = createSignal<AddComponentDraft>({ outpost: props.outposts.length === 1 ? props.outposts[0] : "", product: "", name: "", location: "" });
  const [touched, setTouched] = createSignal<Partial<Record<keyof AddComponentDraft, boolean>>>({});
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const errors = createMemo(() => validateAddComponent(draft()));
  const shown = (k: keyof AddComponentDraft) => (touched()[k] ? errors()[k] : undefined);
  const set = (k: keyof AddComponentDraft, v: string) => {
    setDraft({ ...draft(), [k]: v });
    setTouched({ ...touched(), [k]: true });
  };
  const groups = createMemo(() => productGroups(profiles.data ?? []));

  useFormActions().bind({
    submitLabel: "Add component",
    submitIcon: Plus,
    submit: () => void submit(),
    busy,
    disabled: () => Object.keys(errors()).length > 0,
    cancel: props.close,
  });

  async function submit() {
    if (Object.keys(errors()).length) {
      // An attempt shows every field's hint, not only the ones already touched.
      setTouched({ outpost: true, product: true, name: true, location: true });
      return;
    }
    setBusy(true);
    setErr(null);
    const d = draft();
    try {
      await addSimComponent(d.outpost, { name: d.name.trim(), product: d.product, ...(d.location ? { location: d.location } : {}) });
      await revalidated([simulationQuery.keyFor(), componentsQuery.key]);
      props.close();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form class="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <Show when={err()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
      </Show>
      <FieldRow label="Outpost" info="The outpost whose simulator serves the component. Its endpoints are placed on this outpost, so this outpost's collection polls it." hint={shown("outpost")}>
        <select class="select select-bordered w-full font-data" aria-required="true" value={draft().outpost} onChange={(e) => set("outpost", e.currentTarget.value)} disabled={busy()}>
          <option value="" disabled>Choose an outpost...</option>
          <For each={props.outposts}>{(n) => <option value={n}>{n}</option>}</For>
        </select>
      </FieldRow>
      <FieldRow label="Product" info="What the component is. Each simulator profile answers for its own product and its variants, grouped here by profile; the product's driver decides how collection reads it." hint={shown("product")}>
        <Picker
          class={`${PICKER_CLASS} font-data`}
          aria-required="true"
          read={[["products", profiles]]}
          options={groups().flatMap((g) => g.products.map((p) => ({ value: p, label: p, detail: g.label })))}
          value={draft().product || null}
          onChange={(v) => set("product", v ?? "")}
          disabled={busy() || profiles.isPending}
          placeholder={profiles.isPending ? "Loading profiles..." : "Choose a product..."}
        />
      </FieldRow>
      <FieldRow bind="name" info="The new component's name: lowercase letters, digits and hyphens. The address is chosen for you, the lowest free one in the simulated block." hint={shown("name")}>
        <input
          class={["input input-bordered w-full font-data", { "input-error": !!shown("name") }]}
          autocomplete="off"
          placeholder="lab-display-1"
          aria-required="true"
          value={draft().name}
          onInput={(e) => set("name", e.currentTarget.value)}
          disabled={busy()}
        />
      </FieldRow>
      <Show when={canReadLocations()}>
        <FieldRow label="Location" info="Where the component sits. Optional: an unplaced component is still served and collected.">
          <LocationSelect value={draft().location} onChange={(v) => set("location", v)} addressOf={(l) => l.path || l.name} rootLabel="(unplaced)" disabled={busy()} />
        </FieldRow>
      </Show>
    </form>
  );
}
