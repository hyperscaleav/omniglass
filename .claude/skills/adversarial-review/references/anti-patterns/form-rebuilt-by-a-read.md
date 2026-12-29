## form-rebuilt-by-a-read (fixed; #4239, #4203)

- **Cue:** a form or a draft whose lifetime or value hangs on data the page reads again: a function
  in the JSX that reads a row and returns a form, a render function a shared component calls in its
  JSX with the row (`{p.rowExtra?.(p.rule)}`), a keyed `<Show>` over a row, or an effect that writes
  server data into a draft.
- **Failure:** every read hands back new objects, so the form is built again or the draft is reset.
  What the person typed goes back to the old value with no word, and Save then sends nothing.
- **Fix:** build the form once and pass it the live row as a prop. Hold only what was typed and read
  the rest through (`staged.ts`, the command form), or use `followServer` (`web/src/lib/follow_server.ts`).
  Test by typing, reading again with changed data, and looking; then the opposite, with nothing typed.
- **The same rule at save time:** each field has a base, what the form showed when the person last had it untouched. A write that lands moves the base of only the fields it sent, never the draft. A read updates only fields whose draft equals their base. A save sends only fields whose draft differs from their base (`readFields` and `landedFields` in `follow_server.ts`). Watch for: taking the server's answer as the base, putting sent text back into a box after the person typed on, reading or sending one part of a criterion without the others (`together`), a select whose options come from a different read than the one that re-applies its value, comparing a list whose order means nothing as an ordered one, and writing a row again because the server's value moved.
