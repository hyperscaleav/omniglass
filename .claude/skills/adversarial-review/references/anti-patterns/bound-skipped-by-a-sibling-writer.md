## bound-skipped-by-a-sibling-writer (fixed; found by the #3235 review)

- **Cue:** a rate limit or quota put on one public route that writes a bounded set of rows, while
  another anonymous route writes rows into the same set without charging it.
- **Failure:** OAuth registration was rate limited and the unconsented clients capped, but
  authorize stored a client for every new metadata-document URL with no limit. A stranger serving
  documents at many URLs filled the cap through authorize, and the cap evicted the clients people
  were in the middle of approving, turning an unbounded table into a denial of every pending
  sign-in.
- **Fix:** list every path that writes the bounded rows and charge each to the same admission
  before it writes (`metadataClient`, internal/api/oauth.go;
  `TestMetadataDocumentReadsShareTheRegistrationLimit`).
