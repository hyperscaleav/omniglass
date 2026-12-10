import { For, Show, children } from "solid-js";
import type { JSX } from "@solidjs/web";
import type { LeaveGuard } from "../lib/leave_guard";
import type { TabDef, TabState } from "../lib/tabstate";

// TabRail: the workspace's facet switcher (#790). Which facet shows is the
// HOST's fact (lib/tabstate, #2423): a page keeps it in the URL (`?tab=`, the
// #763 deep-link rule, the default facet carrying no param), a blade in a
// signal, so a blade over a page never rewrites the page's address. One facet
// is no workspace: the rail renders only once there are two.
//
// `guard` is the host's leave guard (lib/leave_guard): switching to ANOTHER
// facet asks it first, so unsaved Configure drafts are not dropped silently.
//
// `end` is a page-wide control the rail carries at its far end, outside the
// tablist (the page's time range, #2304): it governs every facet's content,
// so it sits on the rail rather than inside one facet. `endRef` hands the host
// that slot's element, where the Configure facet draws its Edit and ⋯ menu
// (#2439) so the actions sit inline with the tabs, not in a row of their own.
export default function TabRail(props: { tabs: TabDef[]; state: TabState; guard?: LeaveGuard; end?: JSX.Element; endRef?: (el: HTMLElement) => void }) {
  // Resolved once: reading props.end twice would build the control twice.
  const end = children(() => props.end);
  return (
    <Show when={props.tabs.length > 1}>
      <div data-testid="tab-rail" class="flex flex-wrap items-end gap-x-2 gap-y-1 border-b border-base-300 px-4 pt-2">
      <div role="tablist" class="flex flex-wrap gap-1">
        <For each={props.tabs}>
          {(t) => (
            <button
              type="button"
              role="tab"
              aria-selected={props.state.active() === t.key ? "true" : "false"}
              class={["cursor-pointer rounded-t-md px-3 py-1.5 text-sm", {
                "border border-b-0 border-base-300 bg-base-100 font-medium": props.state.active() === t.key,
                "text-muted hover:text-base-content": props.state.active() !== t.key,
              }]}
             
              onClick={() => {
                const leave = t.key === props.state.active() || !props.guard ? true : props.guard.confirmLeave();
                if (leave === true) return props.state.select(t.key);
                void leave.then((ok) => ok && props.state.select(t.key));
              }}
            >
              {t.label}
            </button>
          )}
        </For>
      </div>
      <Show when={end() || props.endRef}>
        <div ref={(el) => props.endRef?.(el)} class="ml-auto flex items-center gap-2 pb-1">{end()}</div>
      </Show>
      </div>
    </Show>
  );
}
