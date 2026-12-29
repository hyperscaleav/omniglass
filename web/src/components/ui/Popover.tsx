import { layerStyle } from "../../lib/layers";
import { omit, onSettled } from "solid-js";
import type { JSX } from "@solidjs/web";
import { Show, createEffect, createSignal } from "solid-js";
import { Popover as K } from "@kobalte/core/popover";
import { Tooltip as KT } from "@kobalte/core/tooltip";
import { TOOLTIP_CLASS, TOOLTIP_THROUGH_CLASS } from "./Tooltip";
import type { Placement } from "./placement";
import { readOnlyReason, withReason } from "../../lib/read_only";

// Popover: a floating panel opened by a button (#2485), over Kobalte Popover:
// a menu of choices, the column picker. Kobalte owns open on click, Esc and
// outside-click to close, focus into the panel and back to the trigger on
// close; this portals the panel so the grid card or a drawer never clips it
// (why ColumnMenu left a daisyUI in-flow dropdown).
//
// children is the trigger's content and every other attribute (class,
// aria-label, title, disabled) lands on the trigger, a <button>. content is
// the panel; contentClass styles it (the house menu card by default) and
// contentLabel names it. titleThrough is the Tooltip's `through` for
// the title. open/onOpenChange control it, so a choice in the panel can close it. initialFocus picks what takes the focus as the panel
// opens (the choice already made, #2304), else Kobalte's first focusable.
// changes says everything in the panel changes something (New, Snooze), so a
// read-only session greys the button and never opens it (#4252).
// Kobalte 2 moves the focus into a modal popover only, so this one does it: to
// the element initialFocus names, else the panel's first focusable, else the panel.
const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';
export const POPOVER_CLASS = "z-50 rounded-box border border-base-300 bg-base-100 p-1 shadow-2xl focus:outline-none";

export type PopoverProps = Omit<JSX.ButtonHTMLAttributes<HTMLButtonElement>, "content"> & {
  content: JSX.Element;
  placement?: Placement;
  gutter?: number;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  contentClass?: string;
  contentLabel?: string;
  titleThrough?: boolean;
  changes?: boolean;
  initialFocus?: (panel: HTMLElement) => HTMLElement | null | undefined;
  children: JSX.Element;
};

// Gives the focus back to what had it when the panel opened, if the focus was
// in the panel (or lost to the page) when the panel goes.
function FocusReturn(props: { opener: () => HTMLElement | null; children: JSX.Element }) {
  let marker: HTMLSpanElement | undefined;
  onSettled(() => {
    const panel = marker?.closest<HTMLElement>("[role=dialog]");
    return () => {
      const active = document.activeElement;
      if (!active || active === document.body || panel?.contains(active)) props.opener()?.focus();
    };
  });
  return (
    <>
      <span ref={(el) => (marker = el)} hidden />
      {props.children}
    </>
  );
}

export default function Popover(props: PopoverProps) {
  let opener: HTMLElement | null = null;
  const root = props;
  const own = props;
  const trigger = omit(props, "placement", "gutter", "open", "onOpenChange", "content", "contentClass", "contentLabel", "titleThrough", "changes", "initialFocus", "children", "title");
  const refused = () => (props.changes ? readOnlyReason() : undefined);
  const title = () => {
    const why = refused();
    return why ? withReason(props.title as string | undefined, why) : props.title;
  };
  const off = () => (refused() ? { "aria-disabled": "true" as const, "aria-description": refused() } : {});
  // The title's tip closes while the panel is open, so it never lies over it
  // (#3901). Opening or closing the panel drops the tip until the next hover or
  // focus, whether the trigger or the caller does it.
  const [ownOpen, setOwnOpen] = createSignal(false);
  const [tip, setTip] = createSignal(false);
  const isOpen = () => !refused() && (props.open ?? ownOpen());
  createEffect(isOpen, () => { setTip(false); }, { defer: true });
  const change = (o: boolean) => {
    if (refused()) return;
    setOwnOpen(o);
    props.onOpenChange?.(o);
  };
  return (
    <K placement={root.placement ?? "bottom-end"} gutter={root.gutter ?? 4} open={isOpen()} onOpenChange={change}>
      <Show when={title()} fallback={<K.Trigger {...trigger}>{own.children}</K.Trigger>}>
        {/* a title is a tooltip (#2486): shown on hover and keyboard focus, not the native attribute */}
        <KT open={tip() && !isOpen()} onOpenChange={(o) => setTip(o && !isOpen())} gutter={4} openDelay={150} closeDelay={own.titleThrough ? 0 : 100} ignoreSafeArea={own.titleThrough}>
          <KT.Trigger as={K.Trigger} {...(trigger as object)} {...off()}>{own.children}</KT.Trigger>
          <KT.Portal>
            <KT.Content class={own.titleThrough ? TOOLTIP_THROUGH_CLASS : TOOLTIP_CLASS} style={layerStyle("tooltip")}>{title()}</KT.Content>
          </KT.Portal>
        </KT>
      </Show>
      <K.Portal>
        <K.Content
          class={own.contentClass ?? POPOVER_CLASS}
          aria-label={own.contentLabel}
          ref={(panel: HTMLElement) => {
            opener = document.activeElement as HTMLElement | null;
            queueMicrotask(() => {
              const target = own.initialFocus?.(panel) ?? panel.querySelector<HTMLElement>(FOCUSABLE) ?? panel;
              target.focus();
            });
          }}
        >
          <FocusReturn opener={() => opener}>{own.content}</FocusReturn>
        </K.Content>
      </K.Portal>
    </K>
  );
}
