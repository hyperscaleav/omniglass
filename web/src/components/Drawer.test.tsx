import { describe, it, expect, vi } from "vitest";
import { render, fireEvent, screen, flush } from "../testing/render";
import { createSignal, Show } from "solid-js";
import Drawer from "./Drawer";
import { useFormActions } from "../lib/formactions";
import { BladeEditContext, createEditSlot } from "../lib/blades";

// The Drawer OWNS its action rail. A body registers what the buttons do and the
// shell draws them, the same contract BladeStack uses for the blade footer. These
// tests pin that ownership: a body that renders no footer JSX still gets a pinned,
// correctly styled rail, and a body that binds nothing gets no rail at all.

const footer = () => document.querySelector("footer");

describe("Drawer action rail", () => {
  it("renders no rail when the body binds nothing", () => {
    render(() => (
      <Drawer open={true} onClose={() => {}} title="New thing">
        <div>just fields</div>
      </Drawer>
    ));
    expect(footer()).toBeNull();
  });

  it("renders the bound submit button, and the body supplies no footer markup", () => {
    const submit = vi.fn();
    const Body = () => {
      useFormActions().bind({ submitLabel: "Create user", submit });
      return <div>fields only</div>;
    };
    render(() => (
      <Drawer open={true} onClose={() => {}} title="New user">
        <Body />
      </Drawer>
    ));
    const bar = footer()!;
    expect(bar).toBeTruthy();
    const btn = screen.getByRole("button", { name: "Create user" });
    expect(bar.contains(btn)).toBe(true);
    fireEvent.click(btn);
    expect(submit).toHaveBeenCalledOnce();
  });

  it("renders Cancel only when the body binds one", () => {
    const cancel = vi.fn();
    const Body = (p: { withCancel: boolean }) => {
      useFormActions().bind({
        submitLabel: "Create group",
        submit: () => {},
        ...(p.withCancel ? { cancel } : {}),
      });
      return <div>fields</div>;
    };
    const { unmount } = render(() => (
      <Drawer open={true} onClose={() => {}} title="New group">
        <Body withCancel={false} />
      </Drawer>
    ));
    expect(screen.queryByRole("button", { name: "Cancel" })).toBeNull();
    unmount();

    render(() => (
      <Drawer open={true} onClose={() => {}} title="New group">
        <Body withCancel={true} />
      </Drawer>
    ));
    const btn = screen.getByRole("button", { name: "Cancel" });
    fireEvent.click(btn);
    expect(cancel).toHaveBeenCalledOnce();
  });

  it("disables submit when the body reports invalid, and spins while busy", () => {
    const [busy, setBusy] = createSignal(false);
    const [ok, setOk] = createSignal(false);
    const Body = () => {
      useFormActions().bind({
        submitLabel: "Create tag key",
        submit: () => {},
        busy,
        disabled: () => !ok(),
      });
      return <div>fields</div>;
    };
    render(() => (
      <Drawer open={true} onClose={() => {}} title="New tag key">
        <Body />
      </Drawer>
    ));
    const btn = screen.getByRole("button", { name: "Create tag key" }) as HTMLButtonElement;
    expect(btn.disabled).toBe(true);
    setOk(true);
    flush();
    expect(btn.disabled).toBe(false);
    setBusy(true);
    flush();
    expect(btn.disabled).toBe(true);
    expect(btn.querySelector(".loading-spinner")).toBeTruthy();
  });

  // Profile's token Drawer swaps a create form for a reveal panel; each branch
  // binds its own action. The rail must follow the live branch.
  it("follows a body that swaps which branch is mounted", () => {
    const [done, setDone] = createSignal(false);
    const Form = () => {
      useFormActions().bind({ submitLabel: "Create token", submit: () => setDone(true) });
      return <div>form</div>;
    };
    const Reveal = () => {
      useFormActions().bind({ submitLabel: "Done", submit: () => {} });
      return <div>token</div>;
    };
    render(() => (
      <Drawer open={true} onClose={() => {}} title="Create API token">
        <Show when={done()} fallback={<Form />}>
          <Reveal />
        </Show>
      </Drawer>
    ));
    fireEvent.click(screen.getByRole("button", { name: "Create token" }));
    expect(screen.getByRole("button", { name: "Done" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Create token" })).toBeNull();
  });

  // A conversation's composer is no form submit: the body owns it, pinned under
  // the scroll so the transcript scrolls and the composer stays (#1167).
  it("pins a footer slot below the scrolling body", () => {
    render(() => (
      <Drawer open={true} onClose={() => {}} title="omnibot" footer={<textarea aria-label="Message" />}>
        <div>transcript</div>
      </Drawer>
    ));
    const box = screen.getByLabelText("Message");
    const body = screen.getByText("transcript").parentElement!;
    expect(body.contains(box)).toBe(false);
    expect(body.nextElementSibling?.contains(box)).toBe(true);
  });

  // Omnibot opens over whatever page the person is on, a blade included
  // (#2162): a drawer marked above sits over the blade stack, whose blades
  // stack upward from z-index 61.
  it("sits over the blade stack when marked above", () => {
    render(() => (
      <Drawer open={true} onClose={() => {}} title="omnibot" above>
        <div>transcript</div>
      </Drawer>
    ));
    const content = screen.getByRole("dialog");
    const overlay = content.previousElementSibling as HTMLElement;
    expect(Number(content.style.zIndex)).toBeGreaterThan(61 + 100);
    expect(Number(overlay.style.zIndex)).toBe(Number(content.style.zIndex));
  });
});

// A Drawer opened from a body inside a blade (a detail body's Issue command or
// Open simulation, #2423) rises over the blade stack, or it opens behind it.
describe("Drawer inside a blade", () => {
  it("layers over the stack when it sits in a blade", () => {
    render(() => (
      <BladeEditContext value={createEditSlot()}>
        <Drawer open={true} onClose={() => {}} title="Issue a command"><div>fields</div></Drawer>
      </BladeEditContext>
    ));
    expect((screen.getByRole("dialog") as HTMLElement).style.zIndex).toBe("1000");
  });

  it("outside a blade, stays on its own layer", () => {
    render(() => <Drawer open={true} onClose={() => {}} title="New user"><div>fields</div></Drawer>);
    expect((screen.getAllByRole("dialog").at(-1) as HTMLElement).style.zIndex).toBe("");
  });
});

// An open Drawer is modal: the page behind it is hidden from assistive tech, so
// a screen reader reads the drawer and not the page under the scrim. That holds
// for page content that appears while the drawer is open, such as an error
// shown after a refused action; @kobalte/core 2.1.1 left that content exposed.
describe("Drawer is modal to assistive tech", () => {
  it("hides the page behind an open drawer, also what appears there after it opened", async () => {
    const [late, setLate] = createSignal(false);
    render(() => (
      <>
        <button type="button">Behind the drawer</button>
        <Show when={late()}>
          <div role="alert">Arrived behind the drawer</div>
        </Show>
        <Drawer open={true} onClose={() => {}} title="In front">
          <button type="button">In the drawer</button>
        </Drawer>
      </>
    ));
    await flush();
    expect(screen.getByRole("button", { name: "In the drawer" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Behind the drawer" })).toBeNull();
    setLate(true);
    await flush();
    expect(screen.queryByRole("alert")).toBeNull();
  });
});
