import { afterEach, describe, expect, it, vi } from "vitest";
import { effectiveProperties } from "./component_properties";
import { componentInstances } from "./component_instances";
import { getReachability } from "./reachability";
import { valueFacts } from "./value_facts";

vi.mock("./component_properties", () => ({ effectiveProperties: vi.fn() }));
vi.mock("./component_instances", async (real) => ({ ...(await real<typeof import("./component_instances")>()), componentInstances: vi.fn() }));
vi.mock("./reachability", async (real) => ({ ...(await real<typeof import("./reachability")>()), getReachability: vi.fn() }));

const answers = (properties: Promise<never[]>) => {
  vi.mocked(effectiveProperties).mockReturnValue(properties);
  vi.mocked(componentInstances).mockResolvedValue([]);
  vi.mocked(getReachability).mockResolvedValue({ endpoints: [] } as never);
};

afterEach(() => vi.resetAllMocks());

describe("valueFacts", () => {
  it("leaves out only the part a read refuses", async () => {
    for (const status of [403, 404]) {
      answers(Promise.reject({ status }));
      await expect(valueFacts("component", "amp")).resolves.toEqual({ items: [], endpoints: [] });
    }
  });

  // An empty answer would replace what the row already shows, with no retry.
  it("fails when a read fails for any other reason", async () => {
    answers(Promise.reject({ status: 503 }));
    await expect(valueFacts("component", "amp")).rejects.toEqual({ status: 503 });
  });
});
