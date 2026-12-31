import { entityLabel } from "../lib/entities";
import { For, Match, Show, Switch, createMemo } from "solid-js";
import type { Read } from "../lib/read";
import type { ListPortsOutputBody } from "../api/api.gen";
import Eyebrow from "./Eyebrow";
import Button from "./Button";
import { RefreshCw } from "./icons";
import Tooltip from "./ui/Tooltip";
import { describeError } from "../lib/format";
import { valueWords } from "../lib/value_format";
import { withBase } from "../lib/base";
import { endText, keyLabel, middleText, portColumns, rowsOf, rowsText, stateTone, valueOf, type Port, type PortColumn } from "../lib/ports";

// The Ports card (#3808): every port of a component its driver declares as
// ports (a switch's ports, a PDU's outlets), a row each, with everything
// reported under it, the rows its driver maps to it (an LLDP neighbor) and
// what is plugged in. A column empty for every port is not drawn, and the
// card is not drawn at all on a component with no ports.
const HINT =
  "Each port of this component, as its driver reads them: a row of the port table is a port, named by the instance its data is reported under. Its type is the connector (RJ45, IEC outlet) and the tip on it names what it carries (network, PoE, AC power). Every value reported under the port is a column, the rows the driver finds for it (the LLDP neighbor seen on it) are another, and what is plugged in comes from its connections.";

// A neighbor's name fits in this many characters, cut in the middle so its
// end (what tells it apart) shows.
const ROW_TEXT_MAX = 28;

const TONE = { good: "badge-success", bad: "badge-error", plain: "badge-ghost" } as const;

// The page owns the read (it follows the page's poll, so a port going down
// shows without a reload); the card draws it.
export default function PortsCard(props: { read: Read<ListPortsOutputBody> }) {
  const portsQ = props.read;
  const ports = createMemo(() => portsQ.data?.ports ?? []);
  const columns = createMemo(() => portColumns(ports()));
  const endName = createMemo(() => endText(ports()));
  const live = createMemo(() => ports().filter((p) => p.presence === "live").length);

  const Cell = (p: { port: Port; col: PortColumn }) => (
    <Switch>
      <Match when={p.col.kind === "port"}>
        <span class="font-data font-medium">{p.port.name}</span>
        <Show when={p.port.presence === "missing"}>
          <Tooltip as="span" tabIndex={0} class="badge badge-ghost badge-xs ml-1.5 text-muted" content={`The last full read of the ${p.port.row} table did not have ${p.port.name}. Its last values stay until the row expires.`}>
            missing
          </Tooltip>
        </Show>
      </Match>
      <Match when={p.col.kind === "type"}>
        <Tooltip as="span" tabIndex={0} class="whitespace-nowrap" content={`Carries ${(p.port.protocols ?? []).map((x) => x.label).join(", ") || "nothing it names"}.`}>
          {p.port.type_label}
        </Tooltip>
      </Match>
      <Match when={p.col.kind === "state" && p.port.state_key ? valueOf(p.port, p.port.state_key) : undefined}>
        {(s) => <span class={`badge badge-sm badge-soft ${TONE[stateTone(s().value)]}`}>{valueWords(s().value)}</span>}
      </Match>
      <Match when={p.col.kind === "value" ? valueOf(p.port, (p.col as { key: string }).key) : undefined}>
        {(val) => <span class="font-data tabular-nums whitespace-nowrap">{valueWords(val().value, val().unit)}</span>}
      </Match>
      <Match when={p.col.kind === "rows" ? rowsOf(p.port, (p.col as { row: string }).row) : undefined}>
        {(rows) => (
          <Show when={rows().length > 0}>
            <Tooltip
              as="span"
              tabIndex={0}
              aria-label={rowsText(rows(), p.port)}
              class="whitespace-nowrap font-data"
              content={rows()
                .map((r) => `${r.instance}: ${(r.values ?? []).map((x) => `${keyLabel(x)} ${valueWords(x.value, x.unit)}`).join(", ") || "no values"}`)
                .join("; ")}
            >
              {middleText(rowsText(rows(), p.port), ROW_TEXT_MAX)}
            </Tooltip>
          </Show>
        )}
      </Match>
      <Match when={p.col.kind === "plugged"}>
        <span class="flex flex-wrap gap-x-2 whitespace-nowrap">
          <For each={p.port.plugged_in ?? []}>
            {(e) => <a href={withBase(`/components/${e.id}`)} class="hover:underline">{endName()(e)}</a>}
          </For>
          <For each={p.port.unopened ?? []}>{(e) => <span data-testid="hidden-plugged">{entityLabel(e)}</span>}</For>
        </span>
      </Match>
    </Switch>
  );

  return (
    <Show when={!!portsQ.error || ports().length > 0}>
      <section data-testid="leaf-ports" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow
          label="Ports"
          hint={HINT}
          right={
            <Show when={ports().length > 0}>
              <span class="text-xs tabular-nums text-muted">
                {ports().length} {ports().length === 1 ? columns()[0]?.label.toLowerCase() : `${columns()[0]?.label.toLowerCase()}s`}
                <Show when={live() < ports().length}> · {ports().length - live()} missing</Show>
              </span>
            </Show>
          }
        />
        <Show when={portsQ.error}>
          {(err) => (
            <div role="alert" class="mt-2 flex items-center gap-2 rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">
              <span class="flex-1">Could not read its ports: {describeError(err())}</span>
              <Button reads size="xs" icon={RefreshCw} onClick={() => void portsQ.refetch()}>Retry</Button>
            </div>
          )}
        </Show>
        <Show when={ports().length > 0}>
          <div class="mt-2 max-h-96 overflow-auto">
            <table class="table table-sm" aria-label="Ports">
              <thead class="sticky top-0 bg-base-100">
                <tr>
                  <For each={columns()}>{(c) => <th class="whitespace-nowrap">{c.label}</th>}</For>
                </tr>
              </thead>
              <tbody>
                <For each={ports()} keyed={(p) => p.name}>
                  {(p) => (
                    <tr data-testid={`port-${p().name}`} class={p().presence === "missing" ? "text-muted" : ""}>
                      <For each={columns()}>{(c) => <td class="py-1">{<Cell port={p()} col={c} />}</td>}</For>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </div>
        </Show>
      </section>
    </Show>
  );
}
