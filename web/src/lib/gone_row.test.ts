import { describe, it, expect } from "vitest";
import { createRoot, flush } from "solid-js";
import { goneNotice } from "./gone_row";

describe("goneNotice", () => {
  // Selecting the message's words with the mouse ends in a click on it.
  it("keeps the message on a click inside it, and drops it on one elsewhere in the list", () => {
    createRoot((dispose) => {
      const list = document.createElement("div");
      list.innerHTML = '<div role="alert"><span>words</span></div><button>next</button>';
      const gone = goneNotice();
      gone.watch(list);
      gone.say("mic", "this slot was removed", false);
      flush();
      list.querySelector("span")!.click();
      flush();
      expect(gone.notice()).toBe("mic: this slot was removed.");
      list.querySelector("button")!.click();
      flush();
      expect(gone.notice()).toBeNull();
      dispose();
    });
  });
});
