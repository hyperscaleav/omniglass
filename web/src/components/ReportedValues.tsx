import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { withBase } from "../lib/base";
import { reportedItems, reportedValuesQuery, type ReportedOwnerArg } from "../lib/reported";
import { endHref, ROW_GROUPS } from "../lib/relationships";
import { useRead } from "../lib/read";
import { entityLabel } from "../lib/entities";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { listEntries, type TelemetryEntry, type TelemetryItem } from "../lib/telemetry";
import Eyebrow from "./Eyebrow";
import FlatTable, { type FlatColumn } from "./FlatTable";
import { ChipStrip, NameCell, entryItem, observedItem } from "./TelemetryTab";
import { Observed, ValueCell } from "./TelemetryValue";
import SystemName from "./SystemName";
import { useOwnerAddress } from "../lib/owner_address";
import LoadFailed from "./LoadFailed";

// ReportedValues (#3739) is the table on a service's Telemetry tab of what it
// reports on others: the newest value of each thing it sent in about a
// component or a system of its own, with the place it landed. The page that
// holds the value shows it too, with this service named as where it came
// through. Nothing draws when the service reported nothing on others (a
// quiet state takes no space); what the reader may not view is counted, never
// named.

// OwnerLink names the place a value landed by its label, with its address
// beside it (the same pieces the Relationships panel uses), and links to it.
export function OwnerLink(props: { kind: string; id: string; name: string; label?: string; address?: string }): JSX.Element {
  return (
    <a href={withBase(endHref(props.kind, props.id))} class="text-xs">
      <SystemName class="[&_[data-system-label]]:underline [&_[data-system-label]]:decoration-base-content/40 [&_[data-system-label]]:underline-offset-2" label={entityLabel({ label: props.label, name: props.name })} address={props.address} />
    </a>
  );
}

// With an owner given, it is what the managing component reported on that one thing: the
// side panel's values, with no heading to say where they landed. Otherwise the
// rows of one thing sit together under that thing. Either way it is the
// Telemetry list's own table: a value read per row is one line per key with
// its rows folded, and the time is the same Last observed.
export default function ReportedValues(props: { component: string; owner?: ReportedOwnerArg }): JSX.Element {
  const read = useRead(reportedValuesQuery, () => [props.component, props.owner] as const, { retry: false });
  const rows = () => read.data?.rows ?? [];
  const addressOf = useOwnerAddress(() => rows().length > 0 && !props.owner);
  const now = createClock(CLOCK_TICK_MS);
  const shaped = createMemo(() => reportedItems(rows()));
  // The keys opened to their rows, by the thing they landed on; and the row a
  // reader chose in a key's chips.
  const [open, setOpen] = createSignal<ReadonlySet<string>>(new Set());
  const [active, setActive] = createSignal<Record<string, TelemetryItem | undefined>>({});
  const ownerOf = (e: TelemetryEntry) => {
    const x = entryItem(e);
    return x ? (shaped().owners.get(x.id) ?? "") : "";
  };
  const toggle = (owner: string, key: string) =>
    setOpen((s) => {
      const n = new Set(s);
      const k = `${owner}/${key}`;
      if (!n.delete(k)) n.add(k);
      return n;
    });
  // Systems first, then components, the Relationships panel's order and words.
  const groups = createMemo(() =>
    ROW_GROUPS.map((g) => {
      const mine = rows().filter((r) => (r.owner_kind === "system" ? "systems" : "components") === g.key);
      const things = new Map<string, (typeof mine)[number]>();
      for (const r of mine) if (!things.has(r.owner_id)) things.set(r.owner_id, r);
      const entries: TelemetryEntry[] = [...things.keys()].flatMap((id) => {
        const items = shaped().items.filter((x) => shaped().owners.get(x.id) === id);
        const opened = new Set(items.map((x) => x.key).filter((k) => open().has(`${id}/${k}`)));
        const listed = listEntries(items, "key", opened, "");
        return props.owner ? listed : [{ kind: "group", id: `owner:${id}`, level: 2, label: id } as TelemetryEntry, ...listed];
      });
      return { key: g.key, label: g.label, things, entries };
    }),
  );
  const columns: FlatColumn<TelemetryEntry>[] = [
    { key: "name", label: "Name", headClass: "min-w-56 whitespace-nowrap", cellClass: "whitespace-nowrap", cellAt: (e) => <NameCell entry={e} group="key" open={(k) => open().has(`${ownerOf(e())}/${k}`)} onToggle={(k) => toggle(ownerOf(e()), k)} /> },
    {
      key: "value",
      label: "Value",
      headClass: "w-44 whitespace-nowrap",
      cellAt: (e) => {
        const many = () => {
          const x = e();
          return x.kind === "key" && x.row.instances.length > 0 ? x.row : undefined;
        };
        return (
          <Show when={many()} fallback={<Show when={entryItem(e())}>{(it) => <div class="w-44 truncate"><ValueCell item={it()} /></div>}</Show>}>
            {(row) => <ChipStrip row={row()} now={now()} active={active()[`${ownerOf(e())}/${row().key}`]} onActive={(x) => setActive((a) => ({ ...a, [`${ownerOf(e())}/${row().key}`]: x }))} />}
          </Show>
        );
      },
    },
    {
      key: "observed",
      label: "Last observed",
      headClass: "whitespace-nowrap",
      cellClass: "whitespace-nowrap text-xs text-muted",
      cell: (e) => {
        const it = observedItem(e);
        return (
          <span class="inline-flex items-center gap-1.5">
            <Observed item={it} now={now()} />
            <Show when={it && shaped().ended.has(it.id)}><span data-testid="reported-ended">relationship ended</span></Show>
          </span>
        );
      },
    },
  ];
  const more = () => Math.max(0, (read.data?.total ?? 0) - rows().length);
  return (
    <>
      {/* A panel over one thing (owner given) says it itself, once for all it reads. */}
      <Show when={!props.owner && read.error}>
        <LoadFailed what="what it reported on others" error={read.error} retrying={read.isFetching} onRetry={() => read.refetch()} />
      </Show>
      <Show when={rows().length > 0}>
        <section data-testid="reported-values" class="flex min-w-0 flex-col gap-1 pt-4 text-sm">
          <Show when={props.owner} fallback={<Eyebrow label="Reported on others" hint="Values this component sent in about the components and systems it manages or schedules. Each one also shows on the page it landed on, managed by or scheduled by this component." />}>
            <Eyebrow label="Values" />
          </Show>
          <For each={groups()}>
            {(g) => (
              <Show when={g.entries.length > 0}>
                {/* Systems and components apart, as the Relationships panel groups them. */}
                <div data-testid={`reported-group-${g.key}`} class="flex flex-col gap-1">
                  <Show when={props.owner ? undefined : g.label}>{(label) => <Eyebrow label={`${label()} (${g.things.size})`} />}</Show>
                  <div class="overflow-x-auto">
                    <FlatTable
                      label={props.owner ? "Values reported on this" : g.label ? `Values reported on ${g.label.toLowerCase()}` : "Values reported on others"}
                      class="w-full"
                      columns={columns}
                      rows={g.entries}
                      rowKey={(e) => `${e.kind === "group" ? "" : ownerOf(e)}/${e.id}`}
                      heading={(e) => {
                        if (e.kind !== "group") return undefined;
                        const r = g.things.get(e.label);
                        return r ? { label: <OwnerLink kind={r.owner_kind} id={r.owner_id} name={r.owner} label={r.owner_label} address={addressOf(r.owner_kind, r.owner_id)} />, level: 2 } : undefined;
                      }}
                      rowProps={(e) => ({ "data-testid": e.kind === "group" ? `reported-owner-${e.label}` : e.kind === "key" ? `key-row-${e.row.id}` : `item-row-${e.item.id}` })}
                      rowClass={(e) => (e.kind !== "group" && shaped().ended.has(entryItem(e)?.id ?? "") ? "text-faint" : "")}
                    />
                  </div>
                </div>
              </Show>
            )}
          </For>
          <Show when={more() > 0}><p class="text-xs text-muted">and {more()} more</p></Show>
        </section>
      </Show>
    </>
  );
}
