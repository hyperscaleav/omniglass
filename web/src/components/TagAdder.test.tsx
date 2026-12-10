import { describe, it, expect } from "vitest";
import { render } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import TagAdder from "./TagAdder";
import { type Tag, type TagBinding, type EntityKind } from "../lib/tags";
import { uuidFor } from "../lib/testids";
import { serve } from "../testing/server";

const catalog: Tag[] = [
  { id: uuidFor("environment"), name: "environment", applies_to: [], propagates: true, allowed_values: [] },
  { id: uuidFor("category"), name: "category", applies_to: ["component"], propagates: true, allowed_values: [] },
  { id: uuidFor("rack_position"), name: "rack_position", applies_to: ["location"], propagates: true, allowed_values: [] },
];

async function mount(opts: { kind?: EntityKind; canUpdate?: boolean; canCreateKey?: boolean; bindings?: TagBinding[] } = {}) {
  const kind = opts.kind ?? "component";
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  const server = serve({
    "/tags": { tags: catalog },
    [`/${kind}s/{name}:listTags`]: { tags: opts.bindings ?? [{ key: "environment", value: "prod" }] },
  });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <TagAdder kind={kind} name="codec" canUpdate={opts.canUpdate ?? true} canCreateKey={opts.canCreateKey ?? false} />
    </QueryClientProvider>
  ));
  await server.settle();
  return r;
}

describe("TagAdder", () => {
  it("renders each direct binding as a key=value chip", async () => {
    const { container } = await mount({ bindings: [{ key: "environment", value: "prod" }, { key: "category", value: "codec" }] });
    const chips = container.querySelectorAll(".tag-pill");
    const text = Array.from(chips).map((c) => c.textContent);
    expect(text.some((t) => t?.includes("environment") && t?.includes("prod"))).toBe(true);
    expect(text.some((t) => t?.includes("category") && t?.includes("codec"))).toBe(true);
  });

  it("with the update permission, offers the add input and a remove control per chip", async () => {
    const { getByPlaceholderText, getByLabelText } = await mount({ canUpdate: true });
    expect(getByPlaceholderText(/type a key/i)).toBeTruthy();
    expect(getByLabelText("Remove environment")).toBeTruthy();
  });

  it("without the update permission, shows chips read-only (no add input, no remove)", async () => {
    const { container, queryByPlaceholderText } = await mount({ canUpdate: false });
    expect(queryByPlaceholderText(/type a key/i)).toBeNull();
    expect(container.querySelector('[aria-label="Remove environment"]')).toBeNull();
    expect(container.querySelector(".tag-pill")).toBeTruthy(); // chip still shown
  });

  it("shows the empty state when the entity has no tags", async () => {
    const { getByText } = await mount({ bindings: [] });
    expect(getByText(/no tags on this component/i)).toBeTruthy();
  });
});
