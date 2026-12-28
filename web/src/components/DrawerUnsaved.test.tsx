import { describe, it, expect, vi } from "vitest";
import { createSignal, Show } from "solid-js";
import { render, fireEvent, screen, waitFor, flush } from "../testing/render";
import Drawer from "./Drawer";
import { useDrawerDraft } from "../lib/drawerdraft";
import { BladeEditContext, createEditSlot } from "../lib/blades";
import { useFormActions } from "../lib/formactions";

// A Drawer that holds typing asks before a close throws it away (#3913):
// Escape, a click outside and the X. A drawer with nothing typed closes at once.

const ASK = "Discard what you typed?";
const asked = () => screen.queryByRole("alertdialog", { name: ASK });
const drawer = () => screen.getByRole("dialog", { name: "New rule" });

function mount(body: () => ReturnType<typeof Drawer> | Element = () => <input aria-label="Label" />) {
  const onClose = vi.fn();
  const [open, setOpen] = createSignal(true);
  render(() => (
    <Drawer open={open()} onClose={() => { onClose(); setOpen(false); }} title="New rule">
      {body()}
    </Drawer>
  ));
  return { onClose };
}

// What a browser does: the field takes the focus, then its value changes.
const type = (el: HTMLElement, value: string) => {
  fireEvent.focusIn(el);
  fireEvent.input(el, { target: { value } });
  flush();
};

const ways: [string, () => void][] = [
  ["Escape", () => fireEvent.keyDown(drawer(), { key: "Escape" })],
  ["the X", () => fireEvent.click(screen.getByRole("button", { name: "Close" }))],
  [
    "a click outside",
    () => {
      const overlay = drawer().previousElementSibling as HTMLElement;
      fireEvent.pointerDown(overlay, { button: 0, pointerType: "mouse" });
      fireEvent.pointerUp(overlay, { button: 0, pointerType: "mouse" });
      fireEvent.click(overlay);
    },
  ],
];

// Kobalte starts listening for outside presses a tick after it mounts.
const settle = () => new Promise((r) => setTimeout(r, 20));

describe("a drawer holding typed input", () => {
  for (const [how, close] of ways) {
    it(`asks before ${how} closes it`, async () => {
      const { onClose } = mount();
      await settle();
      type(screen.getByLabelText("Label"), "Room is warm");
      close();
      await waitFor(() => expect(asked()).toBeTruthy());
      expect(onClose).not.toHaveBeenCalled();
    });

    it(`closes at once on ${how} when nothing is typed`, async () => {
      const { onClose } = mount();
      await settle();
      close();
      await waitFor(() => expect(onClose).toHaveBeenCalledOnce());
      expect(asked()).toBeNull();
    });
  }

  const escape = () => fireEvent.keyDown(drawer(), { key: "Escape" });

  it("Keep editing keeps the drawer and what was typed", async () => {
    const { onClose } = mount();
    type(screen.getByLabelText("Label"), "Room is warm");
    escape();
    await waitFor(() => expect(asked()).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: "Keep editing" }));
    await waitFor(() => expect(asked()).toBeNull());
    expect(onClose).not.toHaveBeenCalled();
    expect((screen.getByLabelText("Label") as HTMLInputElement).value).toBe("Room is warm");
  });

  // An x means close or cancel, and reads wrong beside the red Discard (#3886).
  it("draws Keep editing with no icon, the x left to the dialog's corner", async () => {
    mount();
    type(screen.getByLabelText("Label"), "Room is warm");
    escape();
    await waitFor(() => expect(asked()).toBeTruthy());
    expect(screen.getByRole("button", { name: "Keep editing" }).querySelector("svg")).toBeNull();
  });

  it("Discard closes it", async () => {
    const { onClose } = mount();
    type(screen.getByLabelText("Label"), "Room is warm");
    escape();
    await waitFor(() => expect(asked()).toBeTruthy());
    fireEvent.click(screen.getByRole("button", { name: "Discard" }));
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce());
    await waitFor(() => expect(asked()).toBeNull());
  });

  const closesAtOnce = async (onClose: ReturnType<typeof vi.fn>) => {
    escape();
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce());
    expect(asked()).toBeNull();
  };

  it("does not ask when the typing was undone", async () => {
    const { onClose } = mount();
    type(screen.getByLabelText("Label"), "x");
    type(screen.getByLabelText("Label"), "");
    await closesAtOnce(onClose);
  });

  it("does not ask for a search box", async () => {
    const { onClose } = mount(() => <input type="search" aria-label="Find" />);
    type(screen.getByLabelText("Find"), "warm");
    await closesAtOnce(onClose);
  });

  it("does not ask for text its owner keeps after the close", async () => {
    const { onClose } = mount(() => <textarea aria-label="Message" data-draft="kept" />);
    type(screen.getByLabelText("Message"), "why is it warm");
    await closesAtOnce(onClose);
  });

  it("does not ask for a field that has since gone", async () => {
    const [shown, setShown] = createSignal(true);
    const { onClose } = mount(() => (
      <div>
        <Show when={shown()}><input aria-label="Label" /></Show>
      </div>
    ));
    type(screen.getByLabelText("Label"), "x");
    setShown(false);
    flush();
    await closesAtOnce(onClose);
  });

  it("counts a code editor, which is not an input", async () => {
    const { onClose } = mount(() => <div contenteditable="true" aria-label="Expression">type here</div>);
    const editor = screen.getByLabelText("Expression");
    fireEvent.focusIn(editor);
    editor.textContent = "value > 30";
    fireEvent.input(editor);
    escape();
    await waitFor(() => expect(asked()).toBeTruthy());
    expect(onClose).not.toHaveBeenCalled();
  });

  // A code editor applies a paste or a picked completion itself, with no
  // input event.
  it("counts a code editor changed with no input event", async () => {
    const { onClose } = mount(() => <div contenteditable="true" aria-label="Expression">type here</div>);
    const editor = screen.getByLabelText("Expression");
    fireEvent.focusIn(editor);
    editor.textContent = "value > 30";
    escape();
    await waitFor(() => expect(asked()).toBeTruthy());
    expect(onClose).not.toHaveBeenCalled();
  });

  // A body whose draft outlives its fields (a tabbed panel) answers for itself.
  it("asks for what the body says it still holds", async () => {
    const Body = () => {
      useDrawerDraft().holds(() => true);
      return <div>another tab</div>;
    };
    const { onClose } = mount(() => <Body />);
    escape();
    await waitFor(() => expect(asked()).toBeTruthy());
    expect(onClose).not.toHaveBeenCalled();
  });

  it("asks above a drawer opened from a blade", async () => {
    render(() => (
      <BladeEditContext value={createEditSlot()}>
        <Drawer open={true} onClose={() => {}} title="New rule"><input aria-label="Label" /></Drawer>
      </BladeEditContext>
    ));
    type(screen.getByLabelText("Label"), "x");
    const under = Number(drawer().style.zIndex);
    fireEvent.keyDown(drawer(), { key: "Escape" });
    await waitFor(() => expect(asked()).toBeTruthy());
    const ask = asked()!;
    expect(Number(ask.parentElement!.style.zIndex)).toBeGreaterThan(under);
  });
});

// While a create is out there is nothing to discard: the drawer's ways out do
// nothing until the answer is in (#4180).
describe("a drawer whose save is out", () => {
  const Saving = () => {
    useFormActions().bind({ submitLabel: "Create", submit: () => {}, busy: () => true });
    return <input aria-label="Label" />;
  };
  for (const [how, close] of ways) {
    it(`stays open on ${how}, and asks nothing`, async () => {
      const { onClose } = mount(() => <Saving />);
      await settle();
      type(screen.getByLabelText("Label"), "Room is warm");
      close();
      await settle();
      expect(asked()).toBeNull();
      expect(onClose).not.toHaveBeenCalled();
      expect(drawer()).toBeTruthy();
    });
  }
});
