import { describe, it, expect, vi, afterEach } from "vitest";
import { cleanup, render, fireEvent, screen } from "../testing/render";
import Drawer from "./Drawer";
import { useFormActions } from "../lib/formactions";

// The Drawer's rail draws what a body binds: one destructive and one submit,
// and, for a panel that holds several of either, a list of each (#3739).
function Body(props: { ends: () => { label: string; ariaLabel?: string; onClick: () => void }[] }) {
  useFormActions().bind({ destructives: props.ends, secondaries: () => [{ label: "Manage Codec", onClick: () => {} }] });
  return <p>body</p>;
}

describe("the Drawer's action rail", () => {
  afterEach(cleanup);

  it("draws every destructive action at the left and every secondary action, each with its own name", () => {
    const one = vi.fn();
    const two = vi.fn();
    render(() => (
      <Drawer open onClose={() => {}} title="t">
        <Body ends={() => [{ label: "End observed by", ariaLabel: "End: Observed by UCC", onClick: one }, { label: "End managed by", onClick: two }]} />
      </Drawer>
    ));
    fireEvent.click(screen.getByRole("button", { name: "End: Observed by UCC" }));
    fireEvent.click(screen.getByRole("button", { name: "End managed by" }));
    expect(one).toHaveBeenCalledTimes(1);
    expect(two).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("button", { name: "Manage Codec" })).toBeTruthy();
  });

  it("draws no rail when the lists are empty", () => {
    render(() => (
      <Drawer open onClose={() => {}} title="t">
        <p>nothing</p>
      </Drawer>
    ));
    expect(document.querySelector("footer")).toBeNull();
  });
});
