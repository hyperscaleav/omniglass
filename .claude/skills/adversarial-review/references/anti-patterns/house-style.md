## house-style (live)

- **Cue:** an em dash in any written artifact; a head-noun-first name that breaks the
  `<qualifier>_<genus>` convention. Also prose a newcomer cannot read (#3377): in a code
  comment, a docs page, an error or log message a person reads, a story caption or title, or a
  commit message, a word they would have to look up where a plain one exists, wordplay, or a
  long winding sentence. The rule is the house style's plain-words line in `CLAUDE.md`
  (about a 6th-grade reading level); `/write-docs` holds the fuller rules for docs pages.
  Also a PR or issue title that does not name the product noun it changes (component, system,
  outpost, event rule, alarm): "moving something needs more rights" names none
  ([titles](../../../contribute/references/titles-and-flows.md#titles), #4505).
- **Failure:** the ship-slice scan red-gates an em dash at rollup; catching it per slice is
  cheaper. Hard prose is not caught by any gate: the reader who needed it simply does not
  understand the comment, the error or the page.
- **Fix:** commas, colons, periods, parentheses; glossary-conformant names. For prose, the
  plainer sentence itself, in the finding's fix. For a title, a better title in the fix. A
  plain-words or title finding is always **advisory**, never blocking: wording never holds a
  merge.
