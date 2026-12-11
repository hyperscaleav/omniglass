import { fireEvent, screen } from "./render";

// tipOf opens a tooltip the way a keyboard user does (Kobalte shows it on focus
// under keyboard modality; jsdom has no hover) and returns its text.
export async function tipOf(trigger: HTMLElement): Promise<string> {
  fireEvent.keyDown(document.body, { key: "Tab" });
  trigger.focus();
  return (await screen.findByRole("tooltip")).textContent ?? "";
}
