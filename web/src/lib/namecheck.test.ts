import { describe, expect, it } from "vitest";
import { nameCheckOf } from "./namecheck";

// A rename form's check reads the dry-run rename's answer (#3008).
describe("nameCheckOf", () => {
  it("reads a served dry run as an available name", () => {
    expect(nameCheckOf(undefined, "av-2")).toEqual({ valid: true, available: true });
  });
  it("reads a 409 as a taken name, in the server's words where it gives them", () => {
    expect(nameCheckOf({ status: 409, detail: "a system named av-2 already exists" }, "av-2")).toEqual({
      valid: true, available: false, reason: "a system named av-2 already exists",
    });
    expect(nameCheckOf({ status: 409 }, "av-2")).toEqual({ valid: true, available: false, reason: "That name is already taken." });
  });
  it("says the server's reason for a 409 that is not about the name, such as a platform row", () => {
    const detail = "the platform system is reserved to Omniglass: it may be relabeled, not renamed, retyped, moved, deleted or given a child system";
    expect(nameCheckOf({ status: 409, detail }, "any-free-name")).toEqual({ valid: true, available: false, reason: detail });
  });
  it("reads a 422 on a bad slug in the words the form has always used", () => {
    expect(nameCheckOf({ status: 422, detail: "validation failed" }, "Bad Name")).toEqual({
      valid: false, available: false, reason: "Use lowercase letters, digits, and hyphens.",
    });
  });
  it("reads a 422 on a uuid-shaped name as the uuid refusal", () => {
    expect(nameCheckOf({ status: 422 }, "019f8754-461f-7b82-b5f2-fc4bbe1c3765").reason).toMatch(/cannot be a uuid/);
  });
  it("throws any other refusal, which is not an answer about the name", () => {
    expect(() => nameCheckOf({ status: 403, detail: "forbidden" }, "x")).toThrow("forbidden");
  });
});
