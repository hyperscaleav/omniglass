import { describe, it, expect, afterEach } from "vitest";
import { cleanup, render, screen, within } from "../testing/render";
import SystemsStrip from "./SystemsStrip";

afterEach(cleanup);

// While the component's memberships are still loading, the card holds its
// place but says nothing: "None" would be a claim it cannot yet make (#3803).
describe("SystemsStrip while loading", () => {
  it("shows the card with no None and no hidden line", () => {
    render(() => <SystemsStrip systems={[]} hidden={0} loading />);
    const strip = screen.getByTestId("strip-systems");
    expect(within(strip).getByText("System")).toBeTruthy();
    expect(within(strip).queryByText("None")).toBeNull();
    expect(within(strip).queryByText(/hidden from you/i)).toBeNull();
  });

  it("says None once it has loaded and the component is in no system", () => {
    render(() => <SystemsStrip systems={[]} hidden={0} />);
    expect(within(screen.getByTestId("strip-systems")).getByText("None")).toBeTruthy();
  });
});
