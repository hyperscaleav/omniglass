
import { Show, children } from "solid-js";
import type { JSX } from "@solidjs/web";
import { Info } from "./icons";
import Tooltip from "./ui/Tooltip";
import type { Placement } from "./ui/placement";
import { withBase } from "../lib/base";

// InfoTip: the small (i) affordance that sits next to a field label and reveals
// help text on hover, keyboard focus or a tap, via the Tooltip wrapper (ui/). The content
// portals to the body so it is never clipped by the form drawer (the escape the
// column menu also needs). Replaces help text rendered muted under the field.
// The trigger must sit OUTSIDE the field's <label> (a labelable button inside it
// steals the label target and pollutes the control's accessible name).
//
// The tip opens BELOW its (i) unless a caller asks otherwise (#3408). The (i)
// sits beside a label or a value, so a tip above it lands on that label and the
// rows above; below, the field it explains stays readable. It still flips up
// when the (i) is at the bottom of the screen.
//
// An optional href renders a "learn more" link at the end of the content and
// widens the close delay so the pointer can travel into the tooltip to click it.
//
// An in-app href (`sameTab`) opens in the console itself, through the router's
// link (so it carries the console's base, /web): a platform panel's key points
// at its series on the server's component.
//
// Children replace the (i) with a trigger of their own (a ladder rung's chip,
// #1059), styled by `class`; the label is then the trigger's whole accessible
// name rather than "More about" it, since the chip is the thing being named.
export default function InfoTip(props: { text: string; label?: string; href?: string; hrefText?: string; sameTab?: boolean; placement?: Placement; class?: string; children?: JSX.Element }) {
  // Resolved once: reading props.children twice (the branch, then the slot)
  // would build the trigger's content twice.
  const trigger = children(() => props.children);
  const content = () => (
    <>
      {props.text}
      <Show when={props.href}>
        {(href) => (
          <>
            {" "}
            <Show
              when={props.sameTab}
              fallback={
                <a href={href()} target="_blank" rel="noopener noreferrer" class="link link-primary whitespace-nowrap font-medium">
                  {props.hrefText ?? "Learn more"} {"\u2197"}
                </a>
              }
            >
              <a href={withBase(href())} class="link link-primary whitespace-nowrap font-medium">
                {props.hrefText ?? "Learn more"} {"\u2192"}
              </a>
            </Show>
          </>
        )}
      </Show>
    </>
  );
  return (
    <Show
      when={trigger()}
      fallback={
        <Tooltip
          placement={props.placement ?? "bottom"}
          closeDelay={props.href ? 350 : 100}
          content={content()}
          aria-label={props.label ? `More about ${props.label}` : "More information"}
          class="og-tap inline-flex text-faint transition-colors hover:text-base-content/70 focus-visible:text-primary focus:outline-none"
        >
          <Info size={13} />
        </Tooltip>
      }
    >
      <Tooltip placement={props.placement ?? "bottom"} closeDelay={props.href ? 350 : 100} content={content()} aria-label={props.label} class={props.class ? `og-tap ${props.class}` : "og-tap"}>
        {trigger()}
      </Tooltip>
    </Show>
  );
}
