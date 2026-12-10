## sentinel-value-in-a-shared-picker (history: the #3513 review found it; the picker's `@server` option stays)

- **Cue:** a shared picker gains an option whose value is a placeholder, not a real record (such as
  `@server`), and only some of its consumers translate that value before they send it.
- **Failure:** the outpost select gained "The server" as `@server`; the endpoint blades mapped it to
  `pinned_to_server`, but Add Component posted `outpost: "@server"`, a 422 "outpost not found", and
  undid the component. With no outposts installed the flow could never finish (#3513).
- **Fix:** translate at every consumer's commit through one helper (`outpostPlacement`), found by
  grepping the control's consumers, or keep the sentinel out of the shared control. Add a test per
  consumer that asserts the request body.
