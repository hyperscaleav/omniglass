import { afterEach, describe, expect, it, vi } from "vitest";
import { api } from "../api/client";
import { COMPONENTS_PAGE, listComponents } from "./components";

afterEach(() => vi.restoreAllMocks());

const row = (n: number) => ({ id: `id-${n}`, name: `c-${n}`, system_count: 0 });

describe("listComponents", () => {
  it("steps offset until every row the API counts has been read (#2942)", async () => {
    const total = COMPONENTS_PAGE + 5;
    const get = vi.spyOn(api, "GET").mockImplementation((async (_p: string, init: { params: { query: { limit: number; offset: number } } }) => {
      const { limit, offset } = init.params.query;
      const rows = Array.from({ length: Math.min(limit, total - offset) }, (_, i) => row(offset + i));
      return { data: { components: rows, total } };
    }) as never);
    const all = await listComponents();
    expect(all).toHaveLength(total);
    expect(new Set(all.map((c) => c.id)).size).toBe(total);
    expect(get).toHaveBeenCalledTimes(2);
  });
  it("stops on an empty page even when the total claims more", async () => {
    vi.spyOn(api, "GET").mockResolvedValue({ data: { components: [], total: 9 } } as never);
    expect(await listComponents()).toEqual([]);
  });
});
