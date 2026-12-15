import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useRead } from "../lib/read";
import Eyebrow from "./Eyebrow";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { rel } from "../lib/format";
import { systemRelationshipsQuery, upstreamHref, type Relationship } from "../lib/relationships";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { LEAF_POLL_MS } from "../lib/component_leaf";

// RelationshipsPanel is what else a system is joined to (#3632, Epic #3624).
// Each live relationship is one row that reads as a sentence from the
// system's side, using the type's own words: "Observed by ucc-platform as
// R-415A", with when the service last reported it. A relationship whose other
// end the caller cannot read is counted, never named (the server already
// leaves it out of the list). Read only: making and ending one is the API's
// and the CLI's job. A system with none renders nothing.

const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);

export default function RelationshipsPanel(props: { system: string }): JSX.Element {
  const now = createClock(CLOCK_TICK_MS);
  // Polls while the page shows, so "last reported" keeps moving and a
  // relationship made or ended elsewhere (the CLI) appears without a reload.
  const rels = useRead(systemRelationshipsQuery, () => [props.system] as const, { refetchInterval: LEAF_POLL_MS });

  const rows = () => rels.data?.relationships ?? [];
  const hidden = () => rels.data?.hidden ?? 0;
  const shown = () => rows().length + hidden() > 0;

  const reported = (r: Relationship) => (r.last_reported_at ? `last reported ${rel(r.last_reported_at, now())}` : "not reported yet");

  return (
    <Show when={shown()}>
      <section data-testid="system-relationships" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
        <Eyebrow label="Relationships" hint="What this system is joined to. An observation means a service, such as a meeting platform, reports on this system under its own id for it. Each row says who, which id, and when the service last reported." />
        <ul class="mt-3 flex flex-col gap-1.5">
          <For each={rows().map((r) => r.id)}>
            {(id) => (
              <Show when={rows().find((r) => r.id === id)}>
                {(r) => (
                  <li data-testid={`relationship-${r().id}`} class="flex flex-wrap items-baseline gap-x-2">
                    <span>
                      {capital(r().downstream_verb)}{" "}
                      <a href={withBase(upstreamHref(r()))} class="font-medium hover:underline">{entityLabel({ label: r().upstream_label, name: r().upstream })}</a>
                      <Show when={r().value}>
                        {" as "}
                        <span class="font-data text-xs break-all">{r().value}</span>
                      </Show>
                    </span>
                    <span class="text-xs text-faint">{reported(r())}</span>
                  </li>
                )}
              </Show>
            )}
          </For>
          <Show when={hidden() > 0}>
            <li class="text-xs text-muted">and {hidden()} more you cannot see</li>
          </Show>
        </ul>
      </section>
    </Show>
  );
}
