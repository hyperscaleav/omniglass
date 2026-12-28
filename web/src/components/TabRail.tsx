import { For, Show, children, createEffect, createSignal, onCleanup, onSettled } from "solid-js";
import type { JSX } from "@solidjs/web";
import { pass, type LeaveGuard } from "../lib/leave_guard";
import type { TabDef, TabState } from "../lib/tabstate";

// TabRail: the workspace's facet switcher (#790). Which facet shows is the
// HOST's fact (lib/tabstate, #2423): a page keeps it in the URL (`?tab=`, the
// #763 deep-link rule, the default facet carrying no param), a blade in a
// signal, so a blade over a page never rewrites the page's address. One facet
// is no workspace: the rail renders only once there are two.
//
// It is one line at every width (#4036): on a narrow screen the tabs scroll
// sideways under a fade on the side that holds more, with the active one kept
// in view, and the page's control stays at the end beside them.
//
// `guard` is the host's leave guard (lib/leave_guard): switching to ANOTHER
// facet asks it first, so unsaved Configure drafts are not dropped silently.
//
// `end` is a page-wide control the rail carries at its far end, outside the
// tablist (the page's time range, #2304): it governs every facet's content,
// so it sits on the rail rather than inside one facet. `endRef` hands the host
// that slot's element, where the Configure facet draws its Edit and ⋯ menu
// (#2439) so the actions sit inline with the tabs, not in a row of their own.
const FADE = {
  left: "[mask-image:linear-gradient(to_right,transparent,black_2rem)]",
  right: "[mask-image:linear-gradient(to_left,transparent,black_2rem)]",
  both: "[mask-image:linear-gradient(to_right,transparent,black_2rem,black_calc(100%-2rem),transparent)]",
};

// inView is where to scroll the list so a tab shows whole, clear of the fades,
// moving it no further than that.
const EDGE = 32;
function inView(list: HTMLElement, tab: HTMLElement): number {
  const start = tab.offsetLeft - list.offsetLeft;
  const from = Math.max(0, start - EDGE);
  const to = start + tab.offsetWidth + EDGE - list.clientWidth;
  return Math.min(from, Math.max(to, list.scrollLeft));
}

export default function TabRail(props: { tabs: TabDef[]; state: TabState; guard?: LeaveGuard; end?: JSX.Element; endRef?: (el: HTMLElement) => void }) {
  // Resolved once: reading props.end twice would build the control twice.
  const end = children(() => props.end);
  const [list, setList] = createSignal<HTMLElement>();
  // Which sides hold tabs out of view.
  const [more, setMore] = createSignal<"left" | "right" | "both">();
  const measure = () => {
    const el = list();
    if (!el) return;
    const left = el.scrollLeft > 1;
    const right = el.scrollLeft + el.clientWidth < el.scrollWidth - 1;
    setMore(left && right ? "both" : left ? "left" : right ? "right" : undefined);
  };
  createEffect(
    () => ({ el: list(), active: props.state.active(), labels: props.tabs.map((t) => t.label).join() }),
    ({ el }) => {
      const tab = el?.querySelector<HTMLElement>('[aria-selected="true"]');
      if (el && tab) el.scrollLeft = inView(el, tab);
      measure();
    },
  );
  onSettled(() => window.addEventListener("resize", measure));
  onCleanup(() => window.removeEventListener("resize", measure));
  return (
    <Show when={props.tabs.length > 1}>
      <div data-testid="tab-rail" class="flex items-end gap-x-2 border-b border-base-300 px-4 pt-2">
      <div role="tablist" ref={setList} data-more={more()} onScroll={measure} class={["flex min-w-0 flex-1 gap-1 overflow-x-auto [scrollbar-width:none]", more() && FADE[more()!]]}>
        <For each={props.tabs}>
          {(t) => (
            <button
              type="button"
              role="tab"
              aria-selected={props.state.active() === t.key ? "true" : "false"}
              class={["shrink-0 cursor-pointer whitespace-nowrap rounded-t-md px-3 py-1.5 text-sm -outline-offset-2", {
                "border border-b-0 border-base-300 bg-base-100 font-medium": props.state.active() === t.key,
                "text-muted hover:text-base-content": props.state.active() !== t.key,
              }]}
              onClick={() => {
                const leave = t.key === props.state.active() || !props.guard ? true : props.guard.confirmLeave();
                if (leave === true) return props.state.select(t.key);
                void leave.then((ok) => ok && pass(() => props.state.select(t.key)));
              }}
            >
              {t.label}
            </button>
          )}
        </For>
      </div>
      <Show when={end() || props.endRef}>
        <div ref={(el) => props.endRef?.(el)} class="flex shrink-0 items-center gap-2 pb-1">{end()}</div>
      </Show>
      </div>
    </Show>
  );
}
