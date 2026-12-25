import { createSignal } from "solid-js";
import Tooltip, { type TooltipProps } from "./Tooltip";

// TapTooltip is a Tooltip that opens on a tap too, for a trigger that does nothing
// else (#4039). A touch screen has no hover, and Kobalte closes a tip on the
// click a tap ends in, so this opens it once that click is over. A tap elsewhere
// closes it, as the pointer leaving does.
export default function TapTooltip(props: Omit<TooltipProps, "open" | "onOpenChange" | "onClick">) {
  const [open, setOpen] = createSignal(false);
  return (
    <Tooltip
      {...props}
      content={props.content}
      open={open()}
      onOpenChange={setOpen}
      onClick={(e: MouseEvent) => {
        if ((e as PointerEvent).pointerType === "touch") setTimeout(() => setOpen(true));
      }}
    />
  );
}
