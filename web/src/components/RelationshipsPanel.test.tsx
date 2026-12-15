import { describe, it, expect } from "vitest";
import { render, within } from "../testing/render";
import RelationshipsPanel from "./RelationshipsPanel";
import { type SystemRelationships, type Relationship } from "../lib/relationships";
import { uuidFor } from "../lib/testids";
import { serve } from "../testing/server";
import { ago, freezeClock } from "../testing/clock";

// The Relationships panel on a system's page (#3632): one sentence per live
// relationship from the system's side, the ones the caller cannot read
// counted and never named, and nothing at all when there are none.
freezeClock();

const UCC = uuidFor("ucc-platform");

const obs = (over: Partial<Relationship> = {}): Relationship =>
  ({
    id: uuidFor("rel-1"),
    type: "observation",
    upstream: "ucc-platform",
    upstream_id: UCC,
    upstream_kind: "component",
    upstream_instance: "R-415A",
    downstream: "boardroom",
    downstream_id: uuidFor("boardroom"),
    downstream_kind: "system",
    key: "ucc-room-id",
    value: "R-415A",
    upstream_verb: "observes",
    downstream_verb: "observed by",
    by: "hand",
    created_at: ago(3600_000),
    last_reported_at: ago(120_000),
    ...over,
  }) as Relationship;

async function mount(body: Partial<SystemRelationships>) {
  const server = serve({
    "/systems/{name}/relationships": { system: "boardroom", relationships: [], hidden: 0, ...body },
  });
  const result = render(() => <RelationshipsPanel system="boardroom" />);
  await server.settle();
  return { ...result, server };
}

describe("RelationshipsPanel", () => {
  it("reads a row as a sentence with a link to the service and when it last reported", async () => {
    const { container, server } = await mount({ relationships: [obs()] });
    const row = within(container).getByTestId(`relationship-${uuidFor("rel-1")}`);
    expect(row.textContent).toContain("Observed by ucc-platform as R-415A");
    expect(row.textContent).toContain("last reported 2m ago");
    expect(within(row).getByRole("link", { name: "ucc-platform" }).getAttribute("href")).toContain(`/components/${UCC}`);
    expect(within(container).getByText("Relationships")).toBeTruthy();
    // The verb rides on the row: no read of the type list is made.
    expect(server.calls.some((c) => c.path === "/relationship-types")).toBe(false);
  });

  it("names each end by its label when it has one, as the other panels do", async () => {
    const { container } = await mount({ relationships: [obs({ upstream_label: "Meeting Platform" })] });
    const row = within(container).getByTestId(`relationship-${uuidFor("rel-1")}`);
    expect(row.textContent).toContain("Observed by Meeting Platform as R-415A");
    expect(within(row).getByRole("link", { name: "Meeting Platform" }).getAttribute("href")).toContain(`/components/${UCC}`);
  });

  it("says not reported yet when the service has not reported", async () => {
    const { container } = await mount({ relationships: [obs({ last_reported_at: undefined })] });
    expect(container.textContent).toContain("not reported yet");
  });

  it("counts relationships it cannot see and names none", async () => {
    const { container } = await mount({ relationships: [obs()], hidden: 2 });
    expect(container.textContent).toContain("and 2 more you cannot see");
  });

  it("shows the count alone when every relationship is hidden", async () => {
    const { container } = await mount({ relationships: [], hidden: 1 });
    expect(container.textContent).toContain("and 1 more you cannot see");
  });

  it("renders nothing when there is nothing to show", async () => {
    const { container } = await mount({ relationships: [], hidden: 0 });
    expect(container.querySelector('[data-testid="system-relationships"]')).toBeNull();
    expect(container.textContent).not.toContain("Relationships");
  });
});
