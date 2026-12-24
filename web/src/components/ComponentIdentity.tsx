import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";

import EntityLink from "./EntityLink";
import { CalcRuleLink } from "./RuleLink";
import type { IdentityValueBody, ValueOriginBody } from "../api/api.gen";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import type { Product } from "../lib/products";
import { endHref, upstreamOf } from "../lib/relationships";
import { valueWords } from "../lib/value_format";
import type { Vendor } from "../lib/vendors";

// ComponentIdentity (#4039) is the second line of a component's card, on every
// tab: which component this is. Its product, its vendor and their phone, then
// the values its driver says identify it, in the driver's order, as the glance
// read answers them. Nothing here is cut short: a pair is a label over its
// value where there is room, a label beside it where there is not, and a long
// value wraps. A pair with nothing to say is not drawn.
export default function ComponentIdentity(props: {
  // The component's product by name, and the catalog's row for it when the
  // reader may see the catalog; loading until that is known.
  productName?: string;
  product?: Product;
  loading?: boolean;
  vendor?: Vendor;
  values: IdentityValueBody[];
}): JSX.Element {
  const vendorName = () => props.product?.vendor && entityLabel({ name: props.product.vendor, label: props.vendor?.label });
  return (
    <Show when={props.productName || props.values.length > 0}>
      <dl data-testid="component-identity" class="flex w-full min-w-0 flex-col gap-y-1 @2xl:flex-row @2xl:flex-wrap @2xl:gap-x-8 @2xl:gap-y-2">
        <Show when={props.productName}>
          {(name) => (
            <Pair name="product" label="Product">
              <Show when={!props.loading} fallback={<span class="invisible">{name()}</span>}>
                <Show when={props.product} fallback={name()}>
                  {(p) => <EntityLink kind="product" entity={p()} class="whitespace-normal!" />}
                </Show>
              </Show>
            </Pair>
          )}
        </Show>
        <Show when={vendorName()}>
          {(name) => (
            <Pair name="vendor" label="Vendor">
              <span class="flex flex-wrap items-baseline gap-x-2">
                {name()}
                <Show when={props.vendor?.support_phone}>
                  {(tel) => <a href={`tel:${tel().replace(/\s/g, "")}`} class="whitespace-nowrap font-data text-xs hover:underline">{tel()}</a>}
                </Show>
              </span>
            </Pair>
          )}
        </Show>
        <For each={props.values} keyed={(v) => v.key}>
          {(v) => (
            <Pair name={v().key} label={entityLabel({ name: v().key, label: v().label })}>
              <Reading value={v().value} unit={v().unit} origin={v().value_origin} />
              <Show when={v().reported !== undefined}>
                <span data-testid="identity-reported" class="block text-xs text-warning">
                  reported <Reading value={v().reported} unit={v().unit} origin={v().reported_origin} />
                </span>
              </Show>
            </Pair>
          )}
        </For>
      </dl>
    </Show>
  );
}

function Pair(props: { name: string; label: string; children: JSX.Element }): JSX.Element {
  return (
    <div data-testid={`identity-${props.name}`} class="grid min-w-0 grid-cols-[7rem_minmax(0,1fr)] items-baseline gap-x-3 @2xl:block">
      <dt class="text-xs leading-5 text-faint">{props.label}</dt>
      <dd class="min-w-0 leading-5">{props.children}</dd>
    </div>
  );
}

// One value, with the component it came through when that was another one (a
// name alone when the reader may not open it) and the calc rule that made it.
function Reading(props: { value: unknown; unit?: string; origin?: ValueOriginBody }): JSX.Element {
  const upstream = () => upstreamOf(props.origin)?.by;
  return (
    <>
      <span class="break-all font-data text-xs">{valueWords(props.value, props.unit)}</span>
      <Show when={props.origin?.rule_id}>{(id) => <> <CalcRuleLink name={props.origin!.rule!} id={id()} /></>}</Show>
      <Show when={upstream()}>
        {(by) => (
          <span data-testid="identity-through" class="text-xs text-faint">
            {" "}through{" "}
            <Show when={by().id} fallback={entityLabel(by())}>
              {(id) => <a href={withBase(endHref("component", id()))} class="underline decoration-base-content/40 underline-offset-2 hover:decoration-current">{entityLabel(by())}</a>}
            </Show>
          </span>
        )}
      </Show>
    </>
  );
}
