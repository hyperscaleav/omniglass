import { layerStyle } from "../../lib/layers";
import { Show, createSignal, omit } from "solid-js";
import type { JSX } from "@solidjs/web";
import { Dynamic } from "@solidjs/web";
import { Tooltip as K } from "@kobalte/core/tooltip";
import type { Placement } from "./placement";
import type { Component } from "solid-js";

// Tooltip: help text revealed on hover or keyboard focus (#2485), over Kobalte
// Tooltip. The content portals to the body, so a card, the grid or a drawer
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
  // Opens on a tap too, for a trigger that does nothing else: a touch screen
  // has no hover, and Kobalte closes a tip on the click a tap ends in. A tap
  // elsewhere closes it.
  tap?: boolean;
  children?: JSX.Element;
  // as={A} and the like forward their own props (href, activeClass, target).
  [attr: string]: any;
};

export default function Tooltip(props: TooltipProps) {
  const root = props;
  const own = props;
  const trigger = omit(props, "placement", "gutter", "openDelay", "closeDelay", "open", "onOpenChange", "content", "as", "contentClass", "contentTestId", "through", "tap", "children");
  const bare = omit(trigger, "tabIndex", "tabindex");
  const [tapped, setTapped] = createSignal(false);
  const onClick = (e: MouseEvent) => {
    if (typeof own.onClick === "function") own.onClick(e as any);
    // After Kobalte's own click handler, which closes the tip.
    if ((e as PointerEvent).pointerType === "touch") setTimeout(() => setTapped(true));
  };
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
        open={root.open ?? (own.tap ? tapped() : undefined)}
        onOpenChange={(open: boolean) => {
          setTapped(open);
          root.onOpenChange?.(open);
        }}
      >
        <K.Trigger as={own.as ?? "button"} type={(own.as ?? "button") === "button" ? "button" : undefined} {...trigger} {...(own.tap ? { onClick } : {})}>
          {own.children}
        </K.Trigger>
        <K.Portal>
          <K.Content class={own.contentClass ?? (own.through ? TOOLTIP_THROUGH_CLASS : TOOLTIP_CLASS)} style={layerStyle("tooltip")} data-testid={own.contentTestId}>{own.content}</K.Content>
        </K.Portal>
      </K>
    </Show>
  );
}
