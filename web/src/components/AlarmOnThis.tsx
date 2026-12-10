import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useMe, canFleet } from "../lib/auth";
import { alarmOnThisHref } from "../lib/rule_form";
import { withBase } from "../lib/base";

// "Alarm on this" (#2432): from a component's metric or property, the way to a
// rule about it. It opens the new-rule form with Reads and the component filled
// in (the page's own URL params, lib/rule_form), so the operator writes only the
// condition. Offered only to a caller who may create a rule. Plain props, so any
// surface that lists a component's keys can mount it with one line.
export default function AlarmOnThis(p: { reads: string; componentId: string; label: string }): JSX.Element {
  const me = useMe();
  return (
    <Show when={canFleet(me.data, "rule", "create")}>
      <a
        href={withBase(alarmOnThisHref(p.reads, p.componentId))}
        class="link text-[11px] text-faint hover:text-base-content"
        aria-label={`Alarm on ${p.label}`}
        data-testid={`alarm-on-${p.reads}`}
      >
        Alarm on this
      </a>
    </Show>
  );
}
