import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor } from "../testing/render";
import CascadeSource from "./CascadeSource";
import { tipOf } from "../testing/tip";

describe("CascadeSource", () => {
  it("shows only the value on the page", () => {
    render(() => <CascadeSource source={{ kind: "location", label: "Campus A" }} data-testid="v">outpost-a</CascadeSource>);
    expect(screen.getByTestId("v").textContent).toBe("outpost-a");
    expect(screen.queryByRole("tooltip")).toBeNull();
  });

  it("opens on keyboard focus with where it was set", async () => {
    render(() => <CascadeSource source={{ kind: "location", label: "Campus A" }} data-testid="v">outpost-a</CascadeSource>);
    const v = screen.getByTestId("v");
    expect(v.getAttribute("tabindex")).toBe("0");
    expect(await tipOf(v)).toBe("Set at Campus A");
  });

  it("opens on hover", async () => {
    render(() => <CascadeSource source={{ kind: "platform" }} data-testid="v">outpost-a</CascadeSource>);
    fireEvent.pointerEnter(screen.getByTestId("v"), { pointerType: "mouse" });
    fireEvent.pointerMove(screen.getByTestId("v"), { pointerType: "mouse" });
    expect((await screen.findByRole("tooltip")).textContent).toBe("Set for the whole platform");
  });

  it("says each kind", async () => {
    render(() => <CascadeSource source={{ kind: "pin" }} data-testid="v">outpost-a</CascadeSource>);
    expect(await tipOf(screen.getByTestId("v"))).toBe("Pinned on this endpoint");
  });

  it("links the owner's name to its page", async () => {
    render(() => <CascadeSource source={{ kind: "location", label: "Campus A", id: "abc" }} data-testid="v">outpost-a</CascadeSource>);
    await tipOf(screen.getByTestId("v"));
    const link = screen.getByRole("link", { name: "Campus A" });
    expect(link.getAttribute("href")).toMatch(/\/locations\/abc$/);
  });

  it("is a plain value with no source", () => {
    render(() => <CascadeSource data-testid="v">outpost-a</CascadeSource>);
    expect(screen.getByTestId("v").getAttribute("tabindex")).toBeNull();
  });

  it("lets a keyboard user follow the source with Enter on the focused value", async () => {
    window.history.pushState({}, "", "/start");
    render(() => <CascadeSource source={{ kind: "location", label: "Campus A", id: "abc" }} data-testid="v">outpost-a</CascadeSource>);
    const v = screen.getByTestId("v");
    await tipOf(v);
    fireEvent.keyDown(v, { key: "Enter" });
    await waitFor(() => expect(window.location.pathname).toMatch(/\/locations\/abc$/));
  });

  it("does nothing on Enter when the source has no page", async () => {
    window.history.pushState({}, "", "/start");
    render(() => <CascadeSource source={{ kind: "platform" }} data-testid="v">outpost-a</CascadeSource>);
    const v = screen.getByTestId("v");
    await tipOf(v);
    fireEvent.keyDown(v, { key: "Enter" });
    expect(window.location.pathname).toBe("/start");
  });
});
