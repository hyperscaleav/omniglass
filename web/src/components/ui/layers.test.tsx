import { describe, it, expect, afterEach } from "vitest";
import { render, screen } from "../../testing/render";
import Drawer from "../Drawer";
import Tooltip from "./Tooltip";
import { Toaster, clearToasts, toast } from "./Toast";
import { BladeEditContext, createEditSlot } from "../../lib/blades";

// A drawer opened from a blade (an alarm opened from a system's Timeline) sits
// over everything. A tooltip and a toast are portaled to the body, so they must
// sit above it or they draw behind it (#3858).
afterEach(() => clearToasts());

const layer = (el: Element) => Number(getComputedStyle(el).zIndex);

describe("overlay layers", () => {
  it("draws a tooltip above a drawer opened from a blade", async () => {
    render(() => (
      <BladeEditContext value={createEditSlot()}>
        <Drawer open={true} onClose={() => {}} title="Alarm">
          <Tooltip content="Send a command" open>
            Send command
          </Tooltip>
        </Drawer>
      </BladeEditContext>
    ));
    const drawer = screen.getByRole("dialog");
    const tip = await screen.findByText("Send a command");
    expect(layer(tip)).toBeGreaterThan(layer(drawer));
  });

  it("draws the toast list above a drawer opened from a blade", async () => {
    render(() => (
      <BladeEditContext value={createEditSlot()}>
        <Drawer open={true} onClose={() => {}} title="Alarm">
          <div>body</div>
        </Drawer>
        <Toaster />
      </BladeEditContext>
    ));
    toast.success("Set input issued");
    await screen.findByTestId("toast");
    const drawer = screen.getByRole("dialog");
    expect(layer(screen.getByTestId("toaster"))).toBeGreaterThan(layer(drawer));
  });
});
