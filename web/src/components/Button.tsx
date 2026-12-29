import { type Component, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import { Dynamic } from "@solidjs/web";
import Tooltip from "./ui/Tooltip";
import { readOnlyReason, withReason } from "../lib/read_only";

// Button is the console's one button primitive. Every button goes through it so
// the intent class, size, icon size, leading gap, and the loading spinner are
// defined ONCE and cannot drift from one hand-written `<button class="btn ...">`
// to the next. Structural-only escapes (a raw `btn` with bespoke layout) are the
// rare exception, not the rule.
//
// - intent: the semantic vocabulary (app.css), never a raw daisyUI color class.
// - icon: pass the icon COMPONENT (not an element), so Button sizes it to match
//   the button size; it renders left of the label, or alone when `square`.
// - loading: swaps the icon for a spinner and disables the button.
// - square: icon-only; `label` becomes the aria-label.
// - class: an escape hatch for layout only (w-full, flex-none, self-start), never
//   for color/emphasis.
// - reads: pressing it changes nothing (Cancel, Retry, a filter, a preview). A
//   button without it is one that changes something, so a read-only session greys
//   it and its hint says why (#4252, lib/read_only).
// - intent "bare": no `btn` look at all, for a chip's X or a menu's row, whose
//   class says how it looks.
type Intent = "action" | "quiet" | "danger" | "warn" | "ok" | "bare";
type Size = "md" | "sm" | "xs";

// Whole class names, written out. Tailwind and daisyUI emit only the classes
// they can find in the source, so a name assembled at runtime never reaches the
// stylesheet: `btn-${size}` shipped every "xs" button at the default 40px,
// larger than an "sm" one, until these were spelled in full. md is daisyUI's
// default and takes no size class.
const INTENT_CLASS: Record<Exclude<Intent, "bare">, string> = {
  action: "btn-action",
  quiet: "btn-quiet",
  danger: "btn-danger",
  warn: "btn-warn",
  ok: "btn-ok",
};
const SIZE_CLASS: Record<Size, string | null> = { md: null, sm: "btn-sm", xs: "btn-xs" };

export default function Button(props: {
  intent?: Intent;
  reads?: boolean;
  size?: Size;
  icon?: Component<{ size?: number }>;
  iconTrailing?: boolean;
  loading?: boolean;
  square?: boolean;
  type?: "button" | "submit";
  disabled?: boolean;
  onClick?: (e: MouseEvent) => void;
  title?: string;
  // The Tooltip's `through`, for a button in a column of them.
  tipThrough?: boolean;
  // Accessible name. For a square (icon-only) button it is the only name, so set
  // it. For a labelled button it overrides the text name (rarely needed).
  label?: string;
  // A toggle's state. Set it and the button announces itself as pressed, which
  // is what a chip in a control group is: not a link that was clicked, but a
  // setting that is on. Left undefined the button is a plain action and carries
  // no aria-pressed at all.
  pressed?: boolean;
  // A disclosure's state, and the panel it shows: set them and the button
  // announces itself as expanded or collapsed, pointing at what it opens.
  expanded?: boolean;
  controls?: string;
  // The id of the words beside it that say what pressing it does.
  describedBy?: string;
  tabindex?: number;
  class?: string;
  children?: JSX.Element;
  [data: `data-${string}`]: string | undefined;
}) {
  const intent = () => props.intent ?? "quiet";
  const size = () => props.size ?? "sm";
  const iconPx = () => (size() === "xs" ? 14 : size() === "md" ? 16 : 15);
  const cls = () => {
    const i = intent();
    if (i === "bare") return ["og-bare", props.class].filter(Boolean).join(" ");
    return ["btn", INTENT_CLASS[i], SIZE_CLASS[size()], props.square ? "btn-square" : "gap-1.5", props.square && "og-tap", props.class]
      .filter(Boolean)
      .join(" ");
  };
  // Its data- attributes. The names are fixed for the button's life; a function
  // spread here would make Kobalte read every prop untracked.
  const data: Record<string, string | undefined> = {};
  for (const k of Object.keys(props).filter((k): k is `data-${string}` => k.startsWith("data-")))
    Object.defineProperty(data, k, { enumerable: true, get: () => props[k] });
  const Icon = () => props.icon;
  const iconEl = (
    <Show when={props.loading} fallback={<Show when={Icon()}>{(ic) => <Dynamic component={ic()} size={iconPx()} />}</Show>}>
      <span class="loading loading-spinner loading-xs" />
    </Show>
  );
  const body = (
    <>
      <Show when={!props.iconTrailing}>{iconEl}</Show>
      <Show when={!props.square}>{props.children}</Show>
      <Show when={props.iconTrailing}>{iconEl}</Show>
    </>
  );
  const aria = () => props.label ?? (props.square ? props.title : undefined);
  const plain = () => (
    <button
      {...data}
      type={props.type ?? "button"}
      aria-describedby={props.describedBy}
      class={cls()}
      disabled={props.disabled || props.loading}
      onClick={(e) => props.onClick?.(e)}
      tabindex={props.tabindex}
      aria-label={aria()}
      aria-pressed={props.pressed === undefined ? undefined : props.pressed ? "true" : "false"}
      aria-expanded={props.expanded === undefined ? undefined : props.expanded ? "true" : "false"}
      aria-controls={props.controls}
    >
      {body}
    </button>
  );
  // A title is a tooltip (#2486): the native attribute never shows on keyboard
  // focus, so a titled button wears the Tooltip wrapper, which does. A natively
  // disabled button takes neither focus nor pointer, so a titled one is
  // aria-disabled instead (greyed by btn-disabled, click swallowed): it stays
  // focusable and can say why it is off, and it is one element throughout, so
  // a button going disabled or loading never remounts under the focus.
  // A read-only session's grey button is off the same way, title or not, and a
  // screen reader hears the reason with its name.
  const refused = () => (props.reads ? undefined : readOnlyReason());
  const off = () => !!(props.disabled || props.loading || refused());
  const hint = () => {
    const why = refused();
    return why ? withReason(props.title, why) : props.title;
  };
  return (
    <Show when={hint()} fallback={plain()}>
      <Tooltip
        {...data}
        content={hint()}
        through={props.tipThrough}
        type={props.type ?? "button"}
        class={cls()}
        onClick={(e: MouseEvent) => {
          if (off()) {
            // Nothing at all, as a natively disabled button: not the form, nor
            // the row it sits in.
            e.preventDefault();
            e.stopPropagation();
            return;
          }
          props.onClick?.(e);
        }}
        tabindex={props.tabindex}
        aria-label={aria()}
        aria-disabled={off() ? "true" : undefined}
        aria-description={refused()}
        aria-pressed={props.pressed === undefined ? undefined : props.pressed ? "true" : "false"}
        aria-expanded={props.expanded === undefined ? undefined : props.expanded ? "true" : "false"}
        aria-controls={props.controls}
      >
        {body}
      </Tooltip>
    </Show>
  );
}
