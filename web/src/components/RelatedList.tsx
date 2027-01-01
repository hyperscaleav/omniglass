import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Eyebrow from "./Eyebrow";
import SeverityBadge from "./SeverityBadge";
import Time from "./Time";
import type { RelatedBody } from "../api/api.gen";
import { withBase } from "../lib/base";
import { drawerHref } from "../lib/drawer_address";
import { can, useMe } from "../lib/auth";

// What a Related to rule linked an alarm or an event to (#4198): the other event,
// where it is, and the rule. It is apart from a cause. Only what the reader may
// open is in the answer, so nothing here is hidden or counted. Nothing is drawn
// where there are none.
const HINT = "Linked by a Related to rule. Nothing is grouped or held back.";

const Where = (p: { r: RelatedBody }) => (
  <>
    <Show when={p.r.component_id}>
      <span>on <a class="link" href={withBase(`/components/${p.r.component_id}`)}>{p.r.component_label || p.r.component}</a></span>
    </Show>
    <Show when={p.r.system_id}>
      <span>on <a class="link" href={withBase(`/systems/${p.r.system_id}`)}>{p.r.system_label || p.r.system}</a></span>
    </Show>
  </>
);

export default function RelatedList(p: { related?: RelatedBody[] | null }): JSX.Element {
  const me = useMe();
  // A rule since deleted has no label: it keeps the name the link was made
  // under, with nowhere to go.
  const opens = (r: RelatedBody) => Boolean(r.rule_label) && can(me.data, "rule", "read");
  return (
    <Show when={p.related?.length}>
      <section class="flex min-w-0 flex-col gap-2" aria-label="Related events" data-testid="related">
        <Eyebrow label="Related events" hint={HINT} />
        <ul class="flex flex-col divide-y divide-base-300 rounded-box border border-base-300">
          <For each={p.related ?? []} keyed={(r) => `${r.rule_id}:${r.event_id}`}>
            {(r) => (
              <li class="flex flex-col gap-0.5 px-3 py-1.5 text-[13px]">
                <span class="flex min-w-0 flex-wrap items-center gap-x-2">
                  <Show when={r().severity}>{(s) => <SeverityBadge name={s()} size="xs" />}</Show>
                  <span class="min-w-0 break-words">
                    <Show when={r().alarm_id} fallback={r().message}>
                      <a class="link" href={withBase(drawerHref("alarm", r().alarm_id!))}>{r().message}</a>
                    </Show>
                  </span>
                </span>
                <span class="flex flex-wrap gap-x-3 text-[12px] text-faint">
                  <span class="font-data">{r().event_type}</span>
                  <Where r={r()} />
                  <Time iso={r().received_at} />
                  <span>
                    {"through "}
                    <Show when={opens(r())} fallback={r().rule_label || r().rule}>
                      <a class="link" href={withBase(drawerHref("correlation_rule", r().rule_id))}>{r().rule_label}</a>
                    </Show>
                  </span>
                </span>
              </li>
            )}
          </For>
        </ul>
      </section>
    </Show>
  );
}
