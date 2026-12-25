import { createSignal } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import { RELATIONSHIPS_TAB } from "./relationships";
import type { DetailHost } from "./tabstate";

// The two filters of the grid on a Relationships tab (#4036): a state and a kind of
// thing, "" for every one. A page keeps them in its address, so a count on the
// Overview and a link from another page open the grid already narrowed, and Back
// takes it back; a blade keeps them to itself, as it does its tab. The kind is `end`
// in the address: `kind` is the Telemetry tab's.
export const STATE_PARAM = "state";
export const END_PARAM = "end";

export type GridFilterValue = { state?: string; kind?: string };
export type GridFilter = {
  state: () => string;
  kind: () => string;
  set: (f: GridFilterValue) => void;
  // Opens the Relationships tab on exactly these rows.
  open: (f: GridFilterValue) => void;
};

const one = (v: string | string[] | undefined) => (Array.isArray(v) ? v[0] : v) ?? "";

export function createGridFilter(host: DetailHost, selectTab: (key: string) => void): GridFilter {
  if (host === "blade") {
    const [at, setAt] = createSignal<GridFilterValue>({});
    return {
      state: () => at().state ?? "",
      kind: () => at().kind ?? "",
      set: (f) => setAt({ ...at(), ...f }),
      open: (f) => {
        setAt(f);
        selectTab(RELATIONSHIPS_TAB);
      },
    };
  }
  const [search, setSearch] = useSearchParams();
  return {
    state: () => one(search[STATE_PARAM]),
    kind: () => one(search[END_PARAM]),
    set: (f) => setSearch({ ...("state" in f ? { [STATE_PARAM]: f.state || undefined } : {}), ...("kind" in f ? { [END_PARAM]: f.kind || undefined } : {}) }, { replace: true }),
    open: (f) => setSearch({ tab: RELATIONSHIPS_TAB, [STATE_PARAM]: f.state || undefined, [END_PARAM]: f.kind || undefined }),
  };
}
