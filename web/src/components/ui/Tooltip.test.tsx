import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, it, expect, vi } from "vitest";
import { render, fireEvent, screen, waitFor } from "../../testing/render";
import Tooltip from "./Tooltip";

// jsdom hover is unreliable; Kobalte opens a tooltip on focus under keyboard
// modality, so a Tab keydown first, then the focus (the kobalte skill).
const focusIn = (el: HTMLElement) => {
  fireEvent.keyDown(document.body, { key: "Tab" });
  el.focus();
};

describe("Tooltip keyboard contract", () => {
  it("is a focusable button that shows its help on focus, described by it, portalled", async () => {
    const { container } = render(() => (
      <div data-testid="clip" style={{ overflow: "hidden" }}>
        <Tooltip aria-label="More about Cadence" content="How often the outpost polls.">
          i
        </Tooltip>
      </div>
    ));
    const trigger = screen.getByRole("button", { name: "More about Cadence" });
    expect(trigger.getAttribute("type")).toBe("button");
    focusIn(trigger);
    const tip = await screen.findByRole("tooltip");
    expect(tip.textContent).toContain("How often the outpost polls.");
    expect(trigger.getAttribute("aria-describedby")).toBe(tip.id);
    expect(container.querySelector("[data-testid=clip]")!.contains(tip)).toBe(false);
  });

  it("dismisses on Esc and keeps the focus on the trigger", async () => {
    render(() => <Tooltip aria-label="Help" content="Body">i</Tooltip>);
    const trigger = screen.getByRole("button", { name: "Help" });
    focusIn(trigger);
    await screen.findByRole("tooltip");
    fireEvent.keyDown(trigger, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("tooltip")).toBeNull());
    expect(document.activeElement).toBe(trigger);
  });

  it("renders a non-button trigger with as, every other attribute on it", () => {
    render(() => (
      <Tooltip as="span" tabIndex={0} data-testid="chip" class="chip" content="Full list">
        three tags
      </Tooltip>
    ));
    const chip = screen.getByTestId("chip");
    expect(chip.tagName).toBe("SPAN");
    expect(chip.className).toContain("chip");
    expect(chip.tabIndex).toBe(0);
  });

  it("lets the pointer through when asked, for a button in a column of them", async () => {
    render(() => <Tooltip through aria-label="Snooze" content="Silence this alarm">i</Tooltip>);
    focusIn(screen.getByRole("button", { name: "Snooze" }));
    const tip = await screen.findByRole("tooltip");
    expect(tip.className).toContain("tip-through");
    // app.css names this parent to take it out of the pointer's way.
    expect(tip.parentElement!.hasAttribute("data-popper-positioner")).toBe(true);
    // Kobalte turns the pointer back on for the card itself, on the element, so the
    // stylesheet has to name the card too, and win (#4036).
    expect(tip.style.pointerEvents).toBe("auto");
    const css = readFileSync(join(__dirname, "..", "..", "app.css"), "utf8");
    expect(css).toMatch(/\[data-popper-positioner\]:has\(> \.tip-through\),\s*\.tip-through\s*\{\s*pointer-events: none !important;/);
  });

  it("is held shut when controlled closed", async () => {
    render(() => <Tooltip open={false} aria-label="Held" content="Never">i</Tooltip>);
    focusIn(screen.getByRole("button", { name: "Held" }));
    await new Promise((r) => setTimeout(r, 250));
    expect(screen.queryByRole("tooltip")).toBeNull();
  });
});

describe("empty and disabled triggers (#2486)", () => {
  it("renders the trigger bare, with no tab stop, when the tip is empty", () => {
    render(() => <Tooltip as="span" tabIndex={0} content={undefined}>plain</Tooltip>);
    const el = screen.getByText("plain");
    expect(el.tagName).toBe("SPAN");
    expect(el.hasAttribute("tabindex")).toBe(false);
  });

  it("still calls the caller's onClick when the tip is empty", () => {
    const onClick = vi.fn();
    render(() => <Tooltip content={undefined} onClick={onClick}>press</Tooltip>);
    fireEvent.click(screen.getByText("press"));
    expect(onClick).toHaveBeenCalledTimes(1);
  });
});

// A tap (#4043): a touch screen has no hover, so the one hint opens on a tap.
// A tap is a pointer down, a pointer up and a click, all of type "touch".
const touch = (type: string, el: Element) => fireEvent(el, Object.assign(new MouseEvent(type, { bubbles: true, cancelable: true }), { pointerType: "touch" }));
const tap = (el: Element) => {
  touch("pointerdown", el);
  touch("pointerup", el);
  touch("click", el);
};

describe("Tooltip on a tap", () => {
  it("opens on a tap and closes on a second tap", async () => {
    render(() => <Tooltip aria-label="Help" content="Body">i</Tooltip>);
    const trigger = screen.getByRole("button", { name: "Help" });
    tap(trigger);
    expect((await screen.findByRole("tooltip")).textContent).toBe("Body");
    tap(trigger);
    await waitFor(() => expect(screen.queryByRole("tooltip")).toBeNull());
  });

  it("forgets a touch that turned into a scroll, so a key press after it opens nothing", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      render(() => <Tooltip aria-label="Help" content="Body">i</Tooltip>);
      const trigger = screen.getByRole("button", { name: "Help" });
      // The browser takes the touch over to scroll: a cancel, and no click.
      touch("pointerdown", trigger);
      touch("pointercancel", trigger);
      fireEvent.click(trigger);
      await vi.advanceTimersByTimeAsync(50);
      expect(screen.queryByRole("tooltip")).toBeNull();
      // One that ended off the trigger sends neither. A key's click has an empty pointer type.
      touch("pointerdown", trigger);
      fireEvent(trigger, Object.assign(new MouseEvent("click", { bubbles: true, cancelable: true }), { pointerType: "" }));
      await vi.advanceTimersByTimeAsync(50);
      expect(screen.queryByRole("tooltip")).toBeNull();
    } finally {
      vi.useRealTimers();
    }
  });

  it("closes on a tap elsewhere and on Escape", async () => {
    render(() => (
      <>
        <Tooltip aria-label="Help" content="Body">i</Tooltip>
        <p data-testid="else">elsewhere</p>
      </>
    ));
    const trigger = screen.getByRole("button", { name: "Help" });
    tap(trigger);
    await screen.findByRole("tooltip");
    touch("pointerdown", screen.getByTestId("else"));
    await waitFor(() => expect(screen.queryByRole("tooltip")).toBeNull());
    tap(trigger);
    await screen.findByRole("tooltip");
    fireEvent.keyDown(trigger, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("tooltip")).toBeNull());
  });

  it("opens one hint at a time", async () => {
    render(() => (
      <>
        <Tooltip aria-label="First" content="One">i</Tooltip>
        <Tooltip aria-label="Second" content="Two">i</Tooltip>
      </>
    ));
    tap(screen.getByRole("button", { name: "First" }));
    await screen.findByText("One");
    tap(screen.getByRole("button", { name: "Second" }));
    await screen.findByText("Two");
    await waitFor(() => expect(screen.queryByText("One")).toBeNull());
    expect(screen.getAllByRole("tooltip")).toHaveLength(1);
  });

  it("does the button's own job on the first tap", async () => {
    const pressed = vi.fn();
    render(() => <Tooltip aria-label="Snooze" content="Silence this alarm" onClick={pressed}>i</Tooltip>);
    tap(screen.getByRole("button", { name: "Snooze" }));
    expect(pressed).toHaveBeenCalledTimes(1);
    await screen.findByRole("tooltip");
  });

  it("leaves a mouse click alone: it does not open", async () => {
    render(() => <Tooltip aria-label="Help" content="Body">i</Tooltip>);
    fireEvent.click(screen.getByRole("button", { name: "Help" }));
    await new Promise((r) => setTimeout(r, 30));
    expect(screen.queryByRole("tooltip")).toBeNull();
  });
});
