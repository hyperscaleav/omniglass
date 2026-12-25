import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";

import EntityLink from "./EntityLink";
import { TriangleAlert } from "./icons";
import TapTooltip from "./ui/TapTooltip";
import type { IdentityValueBody } from "../api/api.gen";
import { entityLabel } from "../lib/entities";
import type { Product } from "../lib/products";
import { valueWords } from "../lib/value_format";
import type { Vendor } from "../lib/vendors";

// ComponentIdentity (#4039) is the second line of a component's card, on every
// tab: which component this is. Its vendor, its product, then the values its
// driver says identify it, in the driver's order and as many as it lists, as the
// glance read answers them. A value stands alone: where it came from is its hint.
// Where there is room, a pair is a label over its value and the pairs fill
// columns, so a long list wraps into lines that stay aligned; where there is not,
// each is a line, the label beside the value. A long value takes two columns and
// wraps; it is never cut.
// A pair with nothing to say is not drawn.
export default function ComponentIdentity(props: {
  // The component's product by name, and the catalog's row for it when the
  // reader may see the catalog; loading until the catalog has answered.
  productName?: string;
  product?: Product;
  loading?: boolean;
  vendor?: Vendor;
  values: IdentityValueBody[];
}): JSX.Element {
  return (
    <Show when={props.productName || props.values.length > 0}>
      <dl
        data-testid="component-identity"
        class="grid w-full min-w-0 grid-cols-1 gap-y-1 @2xl:grid-cols-[repeat(auto-fit,minmax(8.5rem,max-content))] @2xl:gap-x-8 @2xl:gap-y-2"
      >
        <Show when={props.product?.vendor}>
          {(name) => (
            <Pair name="vendor" label="Vendor">
              <Show when={!props.loading} fallback={<span class="invisible">{name()}</span>}>
                <Show when={props.vendor} fallback={name()}>
                  {(v) => <EntityLink kind="vendor" entity={v()} class="og-tap whitespace-normal!" />}
                </Show>
              </Show>
            </Pair>
          )}
        </Show>
        <Show when={props.productName}>
          {(name) => (
            <Pair name="product" label="Product">
              <Show when={!props.loading} fallback={<span class="invisible">{name()}</span>}>
                <Show when={props.product} fallback={name()}>
                  {(p) => <EntityLink kind="product" entity={p()} class="og-tap whitespace-normal!" />}
                </Show>
              </Show>
            </Pair>
          )}
        </Show>
        <For each={props.values} keyed={(v) => v.key}>
          {(v) => (
            <Pair name={v().key} label={entityLabel({ name: v().key, label: v().label })} wide={valueWords(v().value, v().unit).length > COLUMN_CHARS}>
              <Value value={v()} />
            </Pair>
          )}
        </For>
      </dl>
    </Show>
  );
}

// The characters a column holds on one line: a MAC address and a little more.
const COLUMN_CHARS = 20;

function Pair(props: { name: string; label: string; wide?: boolean; children: JSX.Element }): JSX.Element {
  return (
    <div data-testid={`identity-${props.name}`} class={`grid min-w-0 grid-cols-[7rem_minmax(0,1fr)] items-baseline gap-x-3 @2xl:block ${props.wide ? "@2xl:col-span-2" : ""}`}>
      <dt class="text-xs leading-5 text-faint">{props.label}</dt>
      <dd class="min-w-0 leading-5">{props.children}</dd>
    </div>
  );
}

// One value, its hint saying where it came from. Its padding is a finger's 24px
// (the og-tap overlay would stop a mouse from selecting the text to copy). One someone
// typed that is not the one reported is amber, with a mark whose name says so,
// and its hint has both.
function Value(props: { value: IdentityValueBody }): JSX.Element {
  const words = (v: unknown) => valueWords(v, props.value.unit);
  const differs = () => props.value.reported !== undefined;
  return (
    <TapTooltip
      as="span"
      tabIndex={0}
      data-testid="identity-value"
      class={`-mx-1.5 wrap-anywhere rounded-sm px-1.5 py-1 font-data text-xs focus:outline-none focus-visible:ring-1 focus-visible:ring-primary/60 ${differs() ? "text-warning" : ""}`}
      contentClass="max-w-80 rounded-box border border-base-300 bg-base-100 px-2.5 py-1.5 text-xs leading-snug text-base-content shadow-lg"
      content={
        differs() ? (
          <>
          <dl class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-0.5">
            <dt class="text-faint">Typed</dt>
            <dd class="wrap-anywhere font-data">{words(props.value.value)}</dd>
            <dt class="text-faint">Reported</dt>
            <dd class="wrap-anywhere font-data">{words(props.value.reported)}</dd>
          </dl>
          <p class="mt-1">{props.value.reported_origin?.summary}</p>
          </>
        ) : (
          props.value.value_origin?.summary
        )
      }
    >
      <Show when={differs()} fallback={words(props.value.value)}>
        {/* The mark stays with the last few characters, never on a line of its own. */}
        {words(props.value.value).slice(0, -8)}
        <span class="whitespace-nowrap">
          {words(props.value.value).slice(-8)}
          <span role="img" aria-label={`Differs from the reported ${words(props.value.reported)}`} class="ml-1 inline-flex align-[-2px]">
            <TriangleAlert size={12} />
          </span>
        </span>
      </Show>
    </TapTooltip>
  );
}
