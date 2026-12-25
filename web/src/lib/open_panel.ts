import { createEffect, createSignal } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import type { DetailHost } from "./tabstate";

// The side panel a row of a relationship list opens (#3739), named by a key: a
// thing by "side:kind:id", an unmatched record by "unmatched:key:value". On a
// page the key is in the address (RELATED_PARAM), so Back closes the panel and
// a link to it opens it. A blade keeps it to itself, as it does its tab, so the
// page under it neither changes nor drops it (#4036).
export const RELATED_PARAM = "related";
export const UNMATCHED_KEY = "unmatched:";

export type OpenPanel = {
  key: () => string | undefined;
  open: (key: string) => void;
  close: () => void;
  // True while the panel is on its way out, so the drawer plays its exit.
  closing: () => boolean;
};

function keyState(host: DetailHost): { key: () => string | undefined; set: (key: string | undefined, replace?: boolean) => void } {
  if (host === "blade") {
    const [key, setKey] = createSignal<string>();
    return { key, set: (k) => setKey(k) };
  }
  const [search, setSearch] = useSearchParams();
  return {
    key: () => {
      const v = search[RELATED_PARAM];
      return Array.isArray(v) ? v[0] : v;
    },
    set: (k, replace) => setSearch({ [RELATED_PARAM]: k }, { replace }),
  };
}

export function createOpenPanel(o: {
  host: DetailHost;
  // Whether a key is one of this list's: two lists on one tab share the address.
  mine: (key: string) => boolean;
  // Whether the open key names a row, and whether the reads that say so have answered.
  known: (key: string) => boolean;
  ready: () => boolean;
  // What the list tidies once its panel has closed.
  onClosed?: () => void;
}): OpenPanel {
  const state = keyState(o.host);
  const key = () => {
    const k = state.key();
    return k !== undefined && o.mine(k) ? k : undefined;
  };
  // Closing follows the value drawer's way (TelemetryTab.closeDrawer): the
  // drawer plays its exit, then the address drops the key as a step of its own,
  // so Back opens the panel again, and the row it came from takes the focus.
  const [closing, setClosing] = createSignal(false);
  const close = () => {
    const k = key();
    setClosing(true);
    setTimeout(() => {
      state.set(undefined);
      setClosing(false);
      o.onClosed?.();
      if (k) document.querySelector<HTMLElement>(`[data-panel-key="${CSS.escape(k)}"] button`)?.focus();
    }, 0);
  };
  // A key that names nothing is dropped from the address (replacing, so Back
  // does not return to it) once the reads have answered: a stale link, or the
  // last relationship ended from inside its own panel. It is never dropped on a
  // failed read, which could not tell.
  createEffect(
    () => {
      const k = key();
      return k !== undefined && o.ready() && !o.known(k);
    },
    (stale) => {
      if (stale) state.set(undefined, true);
    },
  );
  return { key, open: (k) => state.set(k), close, closing };
}
