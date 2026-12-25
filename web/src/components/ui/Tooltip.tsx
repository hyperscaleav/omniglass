import { layerStyle } from "../../lib/layers";
import { Show, createEffect, createSignal, omit } from "solid-js";
import type { JSX } from "@solidjs/web";
import { Dynamic } from "@solidjs/web";
import { Tooltip as K } from "@kobalte/core/tooltip";
import type { Placement } from "./placement";
import type { Component } from "solid-js";

// Tooltip: help text revealed on hover, keyboard focus or a tap (#2485, #4043),
// over Kobalte Tooltip. The content portals to the body, so a card, the grid or a drawer
// never clips it; the trigger gets aria-describedby to it. children is the
// trigger's content and every other attribute (class, aria-label, tabIndex,
// data-*, style, title) lands on the trigger.
//
// The trigger is a <button type="button"> by default: focusable, so a keyboard
// user reaches the help. as="span" renders a non-button trigger (a chip, a map
// slot); give it tabIndex={0} when it should take the focus. Never put a
// Tooltip trigger inside a <label> (it steals the label and kills hover: the
// kobalte skill's first gotcha); place it beside the label instead.
//
// A tap opens it too, since a touch screen has no hover: Kobalte closes a tip on
// the click a tap ends in, so this opens it once that click is over (and closes
// it when it was open). A tap elsewhere and Escape close it, as the pointer
// leaving does. The trigger's own onClick runs first and is never held back, so a
// button with a hint does its job on the first tap, and a tap that opened a
// panel or left the page opens no hint over it. A mouse click and a key press
// are not taps and change nothing.
//
// open/onOpenChange control it (a tip that only shows when its text is cut
// off). contentClass replaces the house card when a tip holds more than text.
export const TOOLTIP_CLASS =
  "max-w-56 rounded-box border border-base-300 bg-base-100 px-2.5 py-1.5 text-xs font-normal normal-case leading-snug tracking-normal text-base-content shadow-lg";

// The card of a tip the pointer goes through (app.css takes its positioner out
// of the pointer's way too).
export const TOOLTIP_THROUGH_CLASS = `${TOOLTIP_CLASS} tip-through`;

export type TooltipProps = Omit<JSX.HTMLAttributes<HTMLElement>, "content"> & {
  content: JSX.Element;
  as?: keyof JSX.IntrinsicElements | Component<any>;
  type?: "button" | "submit";
  disabled?: boolean;
  placement?: Placement;
  gutter?: number;
  openDelay?: number;
  closeDelay?: number;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  contentClass?: string;
  contentTestId?: string;
  // For a button in a column of them: the tip closes as the pointer leaves the
  // button and the pointer goes through it, so it never blocks the button of
  // the row it lies over.
  through?: boolean;
  children?: JSX.Element;
  // as={A} and the like forward their own props (href, activeClass, target).
  [attr: string]: any;
};

export default function Tooltip(props: TooltipProps) {
  const root = props;
  const own = props;
  const trigger = omit(props, "placement", "gutter", "openDelay", "closeDelay", "open", "onOpenChange", "content", "as", "contentClass", "contentTestId", "through", "children", "onClick", "onPointerDown", "onPointerCancel");
  // The tip's own state, for a tap; a caller that passes open owns it instead.
  const [inner, setInner] = createSignal(false);
  const isOpen = () => (root.open !== undefined ? root.open : inner());
  const change = (v: boolean) => {
    setInner(v);
    root.onOpenChange?.(v);
  };
  let triggerEl: HTMLElement | undefined;
  // A touch on anything else closes it. Kobalte waits for a click it never
  // gets when a finger lands on another hint, so this does not lean on it.
  createEffect(isOpen, (open) => {
    if (!open) return;
    const away = (e: PointerEvent) => {
      if (e.pointerType !== "touch") return;
      const at = e.target as Element | null;
      // The trigger and the hint itself (a link in it must stay tappable).
      if (at && (triggerEl?.contains(at) || at.closest?.('[role="tooltip"]'))) return;
      change(false);
    };
    document.addEventListener("pointerdown", away, true);
    return () => document.removeEventListener("pointerdown", away, true);
  });
  let touching = false;
  let wasOpen = false;
  let dialogs = 0;
  const dialogCount = () => document.querySelectorAll('[role="dialog"]').length;
  const onPointerDown = (e: PointerEvent) => {
    (root.onPointerDown as ((e: PointerEvent) => void) | undefined)?.(e);
    touching = e.pointerType === "touch";
    wasOpen = isOpen();
    dialogs = dialogCount();
  };
  // A touch that became a scroll ends in a cancel and no click.
  const onPointerCancel = (e: PointerEvent) => {
    (root.onPointerCancel as ((e: PointerEvent) => void) | undefined)?.(e);
    touching = false;
  };
  const onClick = (e: MouseEvent) => {
    (root.onClick as ((e: MouseEvent) => void) | undefined)?.(e);
    // A key's click says it came from no pointer; a browser whose clicks don't
    // say leaves it to the touch before.
    const tapped = touching && ((e as Partial<PointerEvent>).pointerType ?? "touch") === "touch";
    touching = false;
    if (!tapped) return;
    const next = !wasOpen;
    setTimeout(() => {
      // The tap did its own job and moved on (a row opened its panel, a link
      // went to another page): the hint would only be left behind.
      if (next && (!triggerEl?.isConnected || dialogCount() > dialogs)) return;
      change(next);
    });
  };
  const bare = omit(props, "placement", "gutter", "openDelay", "closeDelay", "open", "onOpenChange", "content", "as", "contentClass", "contentTestId", "through", "children", "tabIndex", "tabindex");
  // An empty tip (a conditional that resolved to nothing) is no tooltip: the
  // trigger renders bare, without the tabIndex a tip would earn.
  return (
    <Show
      when={own.content}
      fallback={
        <Dynamic component={own.as ?? "button"} {...bare} type={(own.as ?? "button") === "button" ? "button" : undefined}>
          {own.children}
        </Dynamic>
      }
    >
      <K
        placement={root.placement ?? "top"}
        gutter={root.gutter ?? 4}
        openDelay={root.openDelay ?? 150}
        closeDelay={root.closeDelay ?? (root.through ? 0 : 100)}
        ignoreSafeArea={root.through}
        open={isOpen()}
        onOpenChange={change}
      >
        <K.Trigger ref={(el: HTMLElement) => (triggerEl = el)} as={own.as ?? "button"} type={(own.as ?? "button") === "button" ? "button" : undefined} {...trigger} onPointerDown={onPointerDown} onPointerCancel={onPointerCancel} onClick={onClick}>
          {own.children}
        </K.Trigger>
        <K.Portal>
          <K.Content class={own.contentClass ?? (own.through ? TOOLTIP_THROUGH_CLASS : TOOLTIP_CLASS)} style={layerStyle("tooltip")} data-testid={own.contentTestId}>{own.content}</K.Content>
        </K.Portal>
      </K>
    </Show>
  );
}
