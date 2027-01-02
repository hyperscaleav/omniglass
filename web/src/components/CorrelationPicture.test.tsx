import { describe, expect, it } from "vitest";
import { render, screen } from "../testing/render";
import CorrelationPicture from "./CorrelationPicture";
import { resolveIcon } from "./icons";
import { emptyCorrelationDraft } from "../lib/correlation_rules";
import { uuidFor } from "../lib/testids";

const Plain = resolveIcon("box");

// The boxes under the top one stand for any component (#3759), so they take the
// plain component icon whatever type the example's devices are.
describe("CorrelationPicture", () => {
  it("draws the boxes underneath as plain components", () => {
    const kid = (n: number) => ({ id: uuidFor(`k-${n}`), name: `k-${n}`, label: "", events: ["Reachability lost"] });
    const plain = render(() => <Plain size={16} />).container.querySelector("svg")!.innerHTML;
    render(() => (
      <CorrelationPicture
        draft={{ ...emptyCorrelationDraft(), type: "caused_by", protocols: ["ac_power"] }}
        events={[]}
        examples={[{ id: uuidFor("top"), name: "pdu", label: "", alarm: "", kids: [kid(1), kid(2)] }]}
        icons={new Map([[uuidFor("k-1"), "video"], [uuidFor("k-2"), "camera"]])}
      />
    ));
    const boxes = screen.getAllByRole("listitem");
    expect(boxes.map((b) => b.querySelector("svg")!.innerHTML)).toEqual([plain, plain]);
  });
});
