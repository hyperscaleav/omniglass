import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "../api/client";
import { COMPONENTS_PAGE, componentRef, listComponents } from "./components";

afterEach(() => vi.restoreAllMocks());

const row = (n: number) => ({ id: `id-${n}`, name: `c-${n}`, system_count: 0 });
type Query = { limit: number; page_token?: string };
const call = (init: unknown) => (init as { params: { query: Query } }).params.query;

describe("componentRef", () => {
  it("names a component by its name when that is its alone, and otherwise by its uuid", () => {
    const seen = [row(1), row(2), { ...row(3), name: "c-2" }];
    expect(componentRef(seen, "id-1")).toBe("c-1");
    expect(componentRef(seen, "id-2")).toBe("id-2");
    expect(componentRef(seen, "id-9")).toBe("id-9");
    expect(componentRef(undefined, "id-1")).toBe("id-1");
  });
});

describe("listComponents", () => {
  it("follows next_page_token until the last page (#2942)", async () => {
    const get = vi.spyOn(api, "GET").mockImplementation((async (_p: string, init: unknown) => {
      const q = call(init);
      if (!q.page_token) return { data: { components: [row(1), row(2)], total: 3, next_page_token: "t1" } };
      return { data: { components: [row(3)], total: 3 } };
    }) as never);
    const all = await listComponents();
    expect(all.map((c) => c.id)).toEqual(["id-1", "id-2", "id-3"]);
    expect(get).toHaveBeenCalledTimes(2);
    expect(call(get.mock.calls[0][1]).limit).toBe(COMPONENTS_PAGE);
    expect(call(get.mock.calls[1][1]).page_token).toBe("t1");
  });
  it("starts over when a page token goes stale mid-read", async () => {
    let run = 0;
    vi.spyOn(api, "GET").mockImplementation((async (_p: string, init: unknown) => {
      const q = call(init);
      if (!q.page_token) {
        run++;
        return { data: { components: [row(run)], total: 2, next_page_token: `t${run}` } };
      }
      if (run === 1) return { error: { status: 400 }, response: { status: 400 } };
      return { data: { components: [row(9)], total: 2 } };
    }) as never);
    const all = await listComponents();
    expect(all.map((c) => c.id)).toEqual(["id-2", "id-9"]);
  });
  it("gives up on a refusal that is not a stale token", async () => {
    vi.spyOn(api, "GET").mockResolvedValue({ error: { status: 500 }, response: { status: 500 } } as never);
    await expect(listComponents()).rejects.toMatchObject({ status: 500 });
  });
});
