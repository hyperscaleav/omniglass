import { describe, it, expect, vi, beforeEach } from "vitest";
import { listVendors, createVendor, updateVendor, deleteVendor } from "./vendors";
import { uuidFor } from "./testids";
import { marked } from "../testing/server";

// The data layer is the unit under test; fetch is the seam we fake, so these
// assert the request shape and the response handling without a server.
function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(status < 300 ? marked(body) : body), { status, headers: { "Content-Type": "application/json" } });
}

describe("vendors data layer", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it("lists vendors and unwraps the { vendors: [...] } envelope", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({
        vendors: [
          { id: uuidFor("u-crestron"), name: "crestron", label: "Crestron", official: true, icon: "crestron-logo" },
          { id: uuidFor("u-acme"), name: "acme", label: "Acme", official: false },
        ],
      }),
    );
    const rows = await listVendors();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.method).toBe("GET");
    expect(req.url).toContain("/api/v1/vendors");
    expect(rows).toHaveLength(2);
    expect(rows[0]).toMatchObject({ id: uuidFor("u-crestron"), name: "crestron", label: "Crestron", official: true, icon: "crestron-logo" });
  });

  it("returns an empty list when the envelope has no vendors", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({}));
    const rows = await listVendors();
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(rows).toEqual([]);
  });

  it("throws when the list request errors", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ title: "boom" }, 500));
    await expect(listVendors()).rejects.toBeTruthy();
  });

  it("creates a vendor via POST with the body", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({ id: uuidFor("u-acme"), name: "acme", label: "Acme", official: false }, 201),
    );
    await createVendor({ name: "acme", label: "Acme", kind: "manufacturer", website: "https://acme.example" });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.method).toBe("POST");
    expect(req.url).toContain("/api/v1/vendors");
    const sent = await req.json();
    // The POST carries the HANDLE; the uuid is the database's to mint.
    expect(sent).toMatchObject({ name: "acme", label: "Acme", website: "https://acme.example" });
  });

  it("throws when create errors", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ title: "id already exists" }, 409));
    await expect(createVendor({ name: "acme", label: "Acme", kind: "manufacturer" })).rejects.toBeTruthy();
  });

  it("updates a vendor via PATCH to the id path with the body", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      jsonResponse({ id: uuidFor("u-acme"), name: "acme", label: "Acme Corp", official: false }),
    );
    await updateVendor({ namespace: "local", id: "acme" }, { label: "Acme Corp" });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.method).toBe("PATCH");
    expect(req.url).toContain("/api/v1/vendors/local/acme");
    const sent = await req.json();
    expect(sent).toMatchObject({ label: "Acme Corp" });
  });

  it("throws when update errors", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ title: "official vendor is read-only" }, 422));
    await expect(updateVendor({ namespace: "builtin", id: "crestron" }, { label: "X" })).rejects.toBeTruthy();
  });

  it("deletes a vendor by id", async () => {
    const fetchMock = vi.spyOn(globalThis, "fetch").mockResolvedValue(new Response(null, { status: 204 }));
    await deleteVendor({ namespace: "local", id: "acme" });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    const req = fetchMock.mock.calls[0][0] as Request;
    expect(req.method).toBe("DELETE");
    expect(req.url).toContain("/api/v1/vendors/local/acme");
  });

  it("throws when delete errors", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValue(jsonResponse({ title: "official vendor is read-only" }, 422));
    await expect(deleteVendor({ namespace: "builtin", id: "crestron" })).rejects.toBeTruthy();
  });
});
