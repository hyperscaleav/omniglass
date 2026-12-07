import { fireEvent, screen, waitFor, within } from "@solidjs/testing-library";

// Drivers for a Picker in a test, the way a keyboard operator uses it: type
// into the field, then choose from the portalled list (read from the document,
// not the render container).

// Type text into the picker's field; returns the open list's option texts.
export async function typeInPicker(input: HTMLElement, text: string): Promise<string[]> {
  input.focus();
  fireEvent.input(input, { target: { value: text } });
  return within(await screen.findByRole("listbox")).getAllByRole("option").map((o) => o.textContent ?? "");
}

// Type the label and choose the option whose label is exactly it. The option
// is found again just before the click: the list may render its options anew
// while the test awaits (a query landing), and a click on the option it found
// first would land on a detached node and choose nothing (#3336).
export async function pickInPicker(input: HTMLElement, label: string): Promise<void> {
  await typeInPicker(input, label);
  await waitFor(() => optionLabelled(label));
  fireEvent.click(optionLabelled(label));
}

// The open list's option whose label is exactly label. An option's first child
// is its label; the detail follows it.
function optionLabelled(label: string): HTMLElement {
  const o = within(screen.getByRole("listbox")).getAllByRole("option").find((el) => el.firstElementChild?.textContent === label);
  if (!o) throw new Error(`no picker option ${label}`);
  return o;
}
