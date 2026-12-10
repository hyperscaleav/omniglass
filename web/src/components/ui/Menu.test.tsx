import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor } from "../../testing/render";
import Menu from "./Menu";

// The keyboard contract (Kobalte opens a menu on pointerdown for a mouse,
// which jsdom does not model, so these open it as a keyboard user does) the Menu wrapper promises (#3061): open, move, select,
// a detail in place, dismiss, and where the focus goes.
function Subject(p: { picked: string[] }) {
  return (
    <Menu
      label="Actions for Link Speed"
      heading="Link Speed, ge3"
      groups={[
        { label: "Inspect", items: [{ label: "Source", detail: <span>Read by the ports poll.</span> }, { label: "History", onSelect: () => p.picked.push("history") }] },
        { label: "Act", items: [{ label: "Alarm on this", onSelect: () => p.picked.push("alarm") }] },
        { label: "Empty", items: [] },
      ]}
    >
      ⋯
    </Menu>
  );
}

describe("Menu", () => {
  it("opens from its button into a portalled panel with its heading and grouped items", async () => {
    const { container } = render(() => <Subject picked={[]} />);
    fireEvent.keyDown(screen.getByRole("button", { name: "Actions for Link Speed" }), { key: "Enter" });
    const panel = await screen.findByRole("menu");
    expect(container.contains(panel)).toBe(false);
    expect(panel.textContent).toContain("Link Speed, ge3");
    expect(screen.getAllByRole("group").map((g) => g.textContent?.slice(0, 7))).toEqual(["InspectS", "ActAlar"].map((s) => s.slice(0, 7)));
    expect(screen.queryByText("Empty")).toBeNull();
  });

  it("moves with the arrow keys and selects with Enter, closing the menu", async () => {
    const picked: string[] = [];
    render(() => <Subject picked={picked} />);
    const trigger = screen.getByRole("button", { name: "Actions for Link Speed" });
    fireEvent.keyDown(trigger, { key: "ArrowDown" });
    const items = await screen.findAllByRole("menuitem");
    await waitFor(() => expect(document.activeElement).toBe(items[0]));
    fireEvent.keyDown(items[0], { key: "ArrowDown" });
    await waitFor(() => expect(document.activeElement).toBe(items[1]));
    fireEvent.keyDown(items[1], { key: "Enter" });
    await waitFor(() => expect(picked).toEqual(["history"]));
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
  });

  it("shows an item's detail in place, with Back to the items", async () => {
    render(() => <Subject picked={[]} />);
    fireEvent.keyDown(screen.getByRole("button", { name: "Actions for Link Speed" }), { key: "Enter" });
    const source = (await screen.findAllByRole("menuitem"))[0];
    await waitFor(() => expect(document.activeElement).toBe(source));
    fireEvent.keyDown(source, { key: "Enter" });
    expect(await screen.findByText("Read by the ports poll.")).toBeTruthy();
    const back = screen.getByText("‹ Back");
    back.focus();
    fireEvent.keyDown(back, { key: "Enter" });
    expect(await screen.findByText("History")).toBeTruthy();
  });

  // The chosen item unmounts when the detail swaps in, which drops the focus
  // to the body: the arrow keys then reach no menu item. Back takes it, and
  // Back hands it back to the item that opened the detail.
  it("moves the focus to Back on the detail and to the opener on Back", async () => {
    render(() => <Subject picked={[]} />);
    fireEvent.keyDown(screen.getByRole("button", { name: "Actions for Link Speed" }), { key: "Enter" });
    const source = (await screen.findAllByRole("menuitem"))[0];
    await waitFor(() => expect(document.activeElement).toBe(source));
    fireEvent.keyDown(source, { key: "Enter" });
    await screen.findByText("Read by the ports poll.");
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("menuitem", { name: /Back/ })));
    fireEvent.keyDown(document.activeElement!, { key: "Enter" });
    await screen.findByText("History");
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("menuitem", { name: /Source/ })));
  });

  it("closes on Escape from an item's detail", async () => {
    render(() => <Subject picked={[]} />);
    fireEvent.keyDown(screen.getByRole("button", { name: "Actions for Link Speed" }), { key: "Enter" });
    const source = (await screen.findAllByRole("menuitem"))[0];
    await waitFor(() => expect(document.activeElement).toBe(source));
    fireEvent.keyDown(source, { key: "Enter" });
    await screen.findByText("Read by the ports poll.");
    // A browser sends the key's release to the focused element, which the swap
    // has moved; Kobalte 2 ignores Escape while it thinks Enter is still held.
    fireEvent.keyUp(document.activeElement ?? document.body, { key: "Enter" });
    fireEvent.keyDown(screen.getByRole("menu"), { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
  });

  it("closes on Escape and returns the focus to the trigger", async () => {
    render(() => <Subject picked={[]} />);
    const trigger = screen.getByRole("button", { name: "Actions for Link Speed" });
    fireEvent.keyDown(trigger, { key: "Enter" });
    const panel = await screen.findByRole("menu");
    fireEvent.keyDown(panel, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("menu")).toBeNull());
    await waitFor(() => expect(document.activeElement).toBe(trigger));
  });
});

describe("Menu clipping", () => {
  it("mounts the panel outside a scroll container that would clip it", async () => {
    const { container } = render(() => (
      <div data-testid="scroller" style={{ overflow: "hidden", height: "10px" }}>
        <Subject picked={[]} />
      </div>
    ));
    fireEvent.keyDown(screen.getByRole("button", { name: "Actions for Link Speed" }), { key: "Enter" });
    const panel = await screen.findByRole("menu");
    expect(container.querySelector("[data-testid=scroller]")!.contains(panel)).toBe(false);
    expect(document.body.contains(panel)).toBe(true);
  });
});
