import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Collapsible from "./ui/Collapsible";
import InfoTip from "./InfoTip";
import LoadFailed from "./LoadFailed";
import { useRead } from "../lib/read";
import { FAILED_WORDS, alarmCorrelationQuery, correlationRulesQuery } from "../lib/correlation_rules";
import { eventRulesQuery } from "../lib/event_rules";
import { can, useMe } from "../lib/auth";
import type { Alarm } from "../lib/alarms";

// Why an open alarm stands alone (#3759): each correlation rule about its event
// and the first thing that did not fit, evaluated when the section is opened.
const HINT = "Each rule about this event, and the first thing that did not fit, checked now.";

export default function WhyNotGrouped(p: { alarm: Alarm }): JSX.Element {
  return (
    <div class="flex items-start gap-1.5">
      <Collapsible title={<span class="text-sm">Not grouped</span>} contentClass="pt-2" class="min-w-0 flex-1">
        <Verdicts alarm={p.alarm} />
      </Collapsible>
      <InfoTip label="not grouped" text={HINT} />
    </div>
  );
}

function Verdicts(p: { alarm: Alarm }): JSX.Element {
  const me = useMe();
  const readsRules = () => can(me.data, "rule", "read");
  const why = useRead(alarmCorrelationQuery, () => [p.alarm.component_id, p.alarm.id] as const, { retry: false });
  // With the rules in hand, one about another event is left out, whatever the
  // server said of it first: a rule that is off answers "off" for every alarm.
  const rules = useRead(correlationRulesQuery, () => readsRules() && ([] as const));
  const eventRules = useRead(eventRulesQuery, () => readsRules() && ([] as const));
  const key = () => eventRules.data?.find((r) => r.id === p.alarm.raised_by_rule_id)?.sample_key;
  const about = (ruleID: string) => {
    const k = key();
    const rule = rules.data?.find((r) => r.id === ruleID);
    return !k || !rule || rule.event.some((e) => e.sample_key === k);
  };
  const shown = () => (why.data?.rules ?? []).filter((v) => v.failed !== "event" && about(v.rule_id));
  return (
    <Show when={why.data} fallback={<Show when={why.error} fallback={<span class="text-[12px] text-faint">Checking…</span>}><LoadFailed what="why it is not grouped" error={why.error} retrying={why.isFetching} onRetry={() => why.refetch()} /></Show>}>
      <Show when={shown().length > 0} fallback={<span class="text-sm text-muted">No rule is about this event.</span>}>
        <ul class="flex flex-col divide-y divide-base-300 rounded-box border border-base-300" data-testid="why-not-grouped">
          <For each={shown()} keyed={(v) => v.rule_id}>
            {(v) => (
              <li class="flex items-baseline justify-between gap-3 px-3 py-1.5 text-[13px]">
                <span class="min-w-0 truncate">{v().rule_label || v().rule}</span>
                <span class="flex-none text-right text-[12px] text-faint">{v().failed ? (FAILED_WORDS[v().failed!] ?? v().failed) : "fits now"}</span>
              </li>
            )}
          </For>
        </ul>
      </Show>
    </Show>
  );
}
