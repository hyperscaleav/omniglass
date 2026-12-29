// What the property widgets share (#1832): the property fold on the view
// widget shell, the catalog's words for its keys and each value's color, and a
// row per entity.
import { createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import type { ViewHub, ViewBinding } from "../../lib/binding";
import { entityLabel } from "../../lib/entities";
import { propertiesQuery } from "../../lib/properties";
import { foldPropertyState, initPropertyState, propertyView, type PropertyViewModel } from "../../lib/property_series";
import { useRead } from "../../lib/read";
import { declaredValues, valueColorIndex } from "../../lib/state_palette";
import ViewWidget from "./ViewWidget";

export type PropertyWords = {
  // A row's name, with its key's label when the binding reads several.
  name: (row: { label: string; key: string }) => string;
  // A row's name with its key's label, however many the binding reads.
  full: (row: { label: string; key: string }) => string;
  // A key's catalog label, else the key.
  label: (key: string) => string;
  // A value's place in the palette, the same in every row.
  color: (key: string, value: string) => number;
};

export default function PropertyWidget(props: {
  binding: ViewBinding;
  hub?: ViewHub;
  stacked?: boolean;
  children: (view: () => PropertyViewModel, words: PropertyWords) => JSX.Element;
}): JSX.Element {
  // Stretches come from the changes themselves, never from a bucket grid.
  const binding = () => {
    const { step_seconds: _, ...raw } = props.binding;
    return raw;
  };
  const types = useRead(propertiesQuery);
  const words = (view: () => PropertyViewModel): PropertyWords => {
    // Worked out once a view: a row asks for a color per band.
    const palette = createMemo(() => {
      const seen = new Map<string, Set<string>>();
      for (const r of view().rows) {
        const values = seen.get(r.key) ?? new Set<string>();
        for (const s of r.spans) values.add(s.value);
        seen.set(r.key, values);
      }
      const declared = declaredValues(types.data ?? []);
      const index = new Map<string, number>();
      for (const [key, values] of seen) {
        const all = [...values];
        for (const v of all) index.set(`${key}\u0000${v}`, valueColorIndex(declared.get(key), v, all, key));
      }
      return index;
    });
    const label = (key: string) => entityLabel({ name: key, label: types.data?.find((t) => t.name === key)?.label });
    const full = (row: { label: string; key: string }) => `${row.label} · ${label(row.key)}`;
    return {
      label,
      name: (row) => ((binding().keys?.length ?? 0) <= 1 ? row.label : full(row)),
      full,
      color: (key, value) => palette().get(`${key}\u0000${value}`) ?? 0,
    };
  };
  return (
    <ViewWidget
      primitive="property"
      binding={binding()}
      hub={props.hub}
      stacked={props.stacked}
      init={initPropertyState}
      fold={(s, t, now) => foldPropertyState(binding(), s, t, now)}
      view={(s, now) => propertyView(binding(), s, now)}
    >
      {(view) => props.children(view, words(view))}
    </ViewWidget>
  );
}
