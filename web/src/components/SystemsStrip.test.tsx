import { describe, it, expect, afterEach } from "vitest";
import { cleanup, render, screen, within } from "../testing/render";
import SystemsStrip from "./SystemsStrip";

afterEach(cleanup);

// While the component's memberships are still loading, the card holds its
// place but says nothing: "None" would be a claim it cannot yet make (#3803).
describe("SystemsStrip while loading", () => {
  it("shows the card with no None and no hidden line", () => {
    render(() => <SystemsStrip systems={[]} loading />);
    const strip = screen.getByTestId("strip-systems");
    expect(within(strip).getByText("System")).toBeTruthy();
    expect(within(strip).queryByText("None")).toBeNull();
    expect(within(strip).queryByText(/hidden from you/i)).toBeNull();
  });

  it("says None once it has loaded and the component is in no system", () => {
    render(() => <SystemsStrip systems={[]} />);
    expect(within(screen.getByTestId("strip-systems")).getByText("None")).toBeTruthy();
  });

  it("says Hidden from you when the memberships read itself was refused", () => {
    render(() => <SystemsStrip systems={[]} refused={2} />);
    const strip = screen.getByTestId("strip-systems");
    expect(within(strip).getByText("Systems")).toBeTruthy();
    expect(within(strip).getByText("Hidden from you")).toBeTruthy();
  });
});
