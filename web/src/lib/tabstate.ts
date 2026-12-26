import { createEffect, createSignal } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import { can, type Me } from "./auth";

// The detail body's tab state (#2423). Which facet shows is held by the HOST:
// a page keeps it in the URL (`?tab=`, the #763 deep-link rule, the default
// facet carrying no param), a blade in a signal of its own, so a blade over a
// page never rewrites the page's address. The resolver is one for every kind:
// a retired address maps onto the tab that absorbed it, and a bare edit intent
// (`?edit=1`, #800) lands on Configure, whose own hook then begins the edit.

export type TabDef = { key: string; label: string };
export type DetailHost = "page" | "blade";

// configureTab is the tab the one form lives on (#2471), offered to every
// reader of the entity: the page itself already shows what the caller may read,
// and the form shows the same row. A caller who can change or delete it finds
// Configure (Edit, and Delete in the ⋯ menu); one who can only read it finds
// the same form named Details, with neither. The key is the same either way, so
// a link to ?tab=configure lands on it.
export function configureTab(me: Me | null | undefined, kind: string): TabDef {
  const acts = can(me, kind, "update") || can(me, kind, "delete");
  return { key: "configure", label: acts ? "Configure" : "Details" };
}

export type TabState = {
  active: () => string;
  select: (key: string) => void;
};

export type TabOptions = {
  // Retired tab keys and the tab each now lands on.
  legacy?: Record<string, string>;
  // The address keys that open something a tab holds, and that tab (#4036): an
  // address with one and no tab lands there. The key is the tab's own, so it goes
  // when another tab is chosen.
  opens?: Record<string, string>;
};

export function resolveTab(tabs: TabDef[], raw: string | undefined, opts: TabOptions & { edit?: string; opened?: string } = {}): string {
  const t = raw ? (opts.legacy?.[raw] ?? raw) : raw;
  if (t && tabs.some((x) => x.key === t)) return t;
  if (!t && opts.opened && tabs.some((x) => x.key === opts.opened)) return opts.opened;
  if (opts.edit === "1" && tabs.some((x) => x.key === "configure")) return "configure";
  return tabs[0]?.key ?? "";
}

const first = (v: string | string[] | undefined) => (Array.isArray(v) ? v[0] : v);

function createUrlTabState(tabs: () => TabDef[], opts: TabOptions): TabState {
  const [params, setParams] = useSearchParams();
  const opens = Object.entries(opts.opens ?? {});
  const opened = () => opens.find(([key]) => params[key] !== undefined)?.[1];
  // The tab joins such an address (replacing it, so Back is not spent on it):
  // closing what it opened then stays on the tab.
  createEffect(
    () => (first(params.tab) ? undefined : opened()),
    (tab) => {
      if (tab) setParams({ tab }, { replace: true });
    },
  );
  return {
    active: () => resolveTab(tabs(), first(params.tab), { ...opts, edit: first(params.edit), opened: opened() }),
    // Choosing a tab also ends an ?edit=1 landing (the intent is consumed
    // once): left in the address it pinned the page to Configure, so the
    // bare address resolved straight back to it on every return.
    select: (key) => setParams({ tab: key === tabs()[0]?.key ? undefined : key, edit: undefined, ...Object.fromEntries(opens.filter(([, tab]) => tab !== key).map(([k]) => [k, undefined])) }),
  };
}

function createSignalTabState(tabs: () => TabDef[], opts: TabOptions): TabState {
  const [raw, setRaw] = createSignal<string | undefined>(undefined);
  return {
    active: () => resolveTab(tabs(), raw(), opts),
    select: (key) => setRaw(key),
  };
}

export function createTabState(host: DetailHost, tabs: () => TabDef[], opts: TabOptions = {}): TabState {
  return host === "page" ? createUrlTabState(tabs, opts) : createSignalTabState(tabs, opts);
}
