import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useRead } from "../lib/read";
import Eyebrow from "./Eyebrow";
import NotificationStatusPill from "./NotificationStatusPill";
import { RECENT_SHOWN, ofRule, recentNotificationsQuery, type Notification } from "../lib/action_rules";
import { PILL_NEUTRAL, TRANSITION_PILL } from "../lib/subscriptions";
import { fmtTime, rel } from "../lib/format";
import { endHref } from "../lib/relationships";
import Tooltip from "./ui/Tooltip";
import { withBase } from "../lib/base";
import LoadFailed from "./LoadFailed";

// RecentNotifications is a blade's view of what an action rule or a target
// has sent lately (#1346): each message's component or system, the transition
// it is about, where it went and how its delivery stands, newest first, read
// from GET /notifications (scoped by the caller's component and system read,
// exactly as the alarms it is about). A target's rows are narrowed by the
// server; a rule's are picked out of the newest RECENT_WINDOW, since the
// route has no rule filter. It polls, so a test alarm's delivery moves from
// queued to sent in place. Each status wears the shared
// NotificationStatusPill (#1413). A suppressed row's last error is why the
// snooze held it (#1318), not a retry, so it reads plainly, muted.

const POLL_MS = 10_000;

// What a row is about: the system for a system's alarm, else the component
// (#3989). One the reader may not open comes with no id, and is its name as
// plain text (ADR-3869).
function About(p: { n: Notification }): JSX.Element {
  const kind = () => (p.n.system ? "system" : "component");
  const name = () => p.n.system || p.n.component;
  const id = () => (p.n.system ? p.n.system_id : p.n.component_id);
  return (
    <Show when={id()} fallback={<span class="truncate font-medium">{name()}</span>}>
      {(to) => <a href={withBase(endHref(kind(), to()))} class="truncate font-medium hover:underline">{name()}</a>}
    </Show>
  );
}

export default function RecentNotifications(p: { rule?: string; target?: string; hint: string }): JSX.Element {
  const q = useRead(recentNotificationsQuery, () => [{ target: p.target }] as const, { refetchInterval: POLL_MS });
  const rows = () => {
    const ns = q.data ?? [];
    return p.rule ? ofRule(ns, p.rule) : ns.slice(0, RECENT_SHOWN);
  };
  return (
    <section class="flex flex-col gap-2" aria-label="Recent notifications" data-testid="recent-notifications">
      <Eyebrow label="Recent notifications" hint={p.hint} />
      <Show when={!q.isPending} fallback={<span class="text-[12px] text-faint">Loading…</span>}>
        <Show when={!q.error} fallback={<LoadFailed what="notifications" error={q.error} retrying={q.isFetching} onRetry={() => q.refetch()} />}>
          <Show when={rows().length > 0} fallback={<span class="text-[12px] text-faint">Nothing sent yet.</span>}>
            <ul class="flex flex-col divide-y divide-base-300 rounded-box border border-base-300">
              <For each={rows()}>
                {(n) => (
                  <li class="flex flex-col gap-1 px-3 py-2 text-sm" data-testid="recent-notification" data-status={n.status}>
                    <span class="flex min-w-0 items-center gap-2">
                      <About n={n} />
                      <span class={TRANSITION_PILL[n.transition] ?? PILL_NEUTRAL}>{n.transition}</span>
                      <span class="ml-auto flex flex-none items-center gap-2">
                        <NotificationStatusPill status={n.status} reason={n.last_error} />
                        <Tooltip as="span" tabIndex={0} class="w-16 text-right text-[11px] tabular-nums text-faint" content={fmtTime(n.created_at)}>{rel(n.created_at)}</Tooltip>
                      </span>
                    </span>
                    <span class="flex min-w-0 items-center gap-1.5 text-[11px] text-faint">
                      <span class="truncate">
                        {p.rule ? "to " : "from "}
                        <span class="font-data text-base-content/70">{p.rule ? n.target : n.action_rule || "a subscription"}</span>
                        <Show when={n.recipient}>
                          {(who) => <> for <span class="font-data text-base-content/70">{who()}</span></>}
                        </Show>
                        {` by ${n.channel}`}
                      </span>
                    </span>
                    <Show when={n.last_error}>
                      <Tooltip as="span" tabIndex={0}
                        class={["line-clamp-2 text-[11px] [overflow-wrap:anywhere]", { "text-error": n.status === "failed", "text-faint": n.status !== "failed" }]}
                        content={n.last_error}
                        data-testid="recent-notification-error"
                      >
                        {n.status === "queued" ? `Retrying: ${n.last_error}` : n.last_error}
                      </Tooltip>
                    </Show>
                  </li>
                )}
              </For>
            </ul>
          </Show>
        </Show>
      </Show>
    </section>
  );
}
