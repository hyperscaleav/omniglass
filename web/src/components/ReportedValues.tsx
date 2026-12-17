import { For, Show, createMemo } from "solid-js";
import type { ReportedValueBody } from "../api/api.gen";
import type { JSX } from "@solidjs/web";
import { withBase } from "../lib/base";
import { hiddenWords, reportedValuesQuery } from "../lib/reported";
import { endHref } from "../lib/relationships";
import { useRead } from "../lib/read";
import { entityLabel } from "../lib/entities";
import { fmtTime } from "../lib/format";
import Eyebrow from "./Eyebrow";
import SystemName from "./SystemName";
import { useOwnerAddress } from "../lib/owner_address";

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

const show = (v: unknown): string => (v === "" || v == null ? "none" : typeof v === "string" ? v : JSON.stringify(v));

export default function ReportedValues(props: { component: string }): JSX.Element {
  const read = useRead(reportedValuesQuery, () => [props.component] as const, { retry: false });
  const rows = () => read.data?.rows ?? [];
  const addressOf = useOwnerAddress(() => rows().length > 0);
  const hidden = () => read.data?.hidden ?? 0;
  // Two rows for one key on one place are two endpoints of the service: the
  // endpoint is what tells them apart, so it shows only then.
  const keyOf = (r: ReportedValueBody) => `${r.owner_id} ${r.kind} ${r.key} ${r.instance ?? ""}`;
  const twins = createMemo(() => {
    const n = new Map<string, number>();
    for (const r of rows()) n.set(keyOf(r), (n.get(keyOf(r)) ?? 0) + 1);
    return n;
  });
  const more = () => Math.max(0, (read.data?.total ?? 0) - rows().length);
  return (
    <Show when={rows().length > 0 || hidden() > 0}>
      <section data-testid="reported-values" class="flex min-w-0 flex-col gap-1 pt-4 text-sm">
        <Eyebrow label="Reported on others" hint="Values this service sent in about other components and systems. Each one also shows on the page it landed on, observed by this service." />
        <Show when={rows().length > 0}>
          <div class="overflow-x-auto">
            <table class="table table-sm w-full" aria-label="Values reported on others">
              <thead>
                <tr><th>Landed on</th><th>Name</th><th>Value</th><th class="whitespace-nowrap">Last reported</th></tr>
              </thead>
              <tbody>
                <For each={rows()}>
                  {(r) => (
                    <tr data-testid="reported-value-row" class={r.relationship_ended ? "text-faint" : ""}>
                      <td><OwnerLink kind={r.owner_kind} id={r.owner_id} name={r.owner} label={r.owner_label} address={addressOf(r.owner_kind, r.owner_id)} /></td>
                      <td class="font-data text-xs">{entityLabel({ name: r.key, label: r.label })}{r.instance ? ` (${r.instance})` : ""}<Show when={r.endpoint && (twins().get(keyOf(r)) ?? 0) > 1}><span data-testid="reported-endpoint" class="text-faint">{` via ${r.endpoint}`}</span></Show></td>
                      <td class="font-data text-xs">{show(r.value)}{r.unit ? ` ${r.unit}` : ""}</td>
                      <td class="whitespace-nowrap text-xs text-muted">{fmtTime(r.ts)}<Show when={r.relationship_ended}><span data-testid="reported-ended">{", relationship ended"}</span></Show></td>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </div>
        </Show>
        <Show when={more() > 0}><p class="text-xs text-muted">and {more()} more</p></Show>
        <Show when={hidden() > 0}><p data-testid="reported-hidden" class="text-xs text-muted">{hiddenWords(hidden(), rows().length)}</p></Show>
      </section>
    </Show>
  );
}
