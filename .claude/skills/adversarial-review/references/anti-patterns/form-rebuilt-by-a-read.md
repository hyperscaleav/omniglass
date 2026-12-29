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
- **The same rule at save time:** a save sends what the person changed since the form opened or last saved, compared with what the form held then, never with the server's newest. Watch for: filling every field again after part of a save landed (keep what was typed since: `keepTyped`), comparing a list whose order means nothing as an ordered one, and writing a row again because the server's value moved.
