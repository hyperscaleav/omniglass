// What the property widgets share (#1832): the property fold on the view
// widget shell, the catalog's words for its keys and each value's color, and a
// row per entity.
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
  // A value's place in the palette, the same in every row.
  color: (key: string, value: string) => number;
};

export default function PropertyWidget(props: {
  binding: ViewBinding;
  hub?: ViewHub;
  children: (view: () => PropertyViewModel, words: PropertyWords) => JSX.Element;
}): JSX.Element {
  // Stretches come from the changes themselves, never from a bucket grid.
  const binding = () => {
    const { step_seconds: _, ...raw } = props.binding;
    return raw;
  };
  const types = useRead(propertiesQuery);
  const words = (view: () => PropertyViewModel): PropertyWords => ({
    name: (row) => {
      if ((binding().keys?.length ?? 0) <= 1) return row.label;
      const type = types.data?.find((t) => t.name === row.key);
      return `${row.label} · ${entityLabel({ name: row.key, label: type?.label })}`;
    },
    color: (key, value) => {
      const seen = view().rows.filter((r) => r.key === key).flatMap((r) => r.spans.map((s) => s.value));
      return valueColorIndex(declaredValues(types.data ?? []).get(key), value, seen);
    },
  });
  return (
    <ViewWidget
      primitive="property"
      binding={binding()}
      hub={props.hub}
      init={initPropertyState}
      fold={(s, t, now) => foldPropertyState(binding(), s, t, now)}
      view={(s, now) => propertyView(binding(), s, now)}
    >
      {(view) => props.children(view, words(view))}
    </ViewWidget>
  );
}
