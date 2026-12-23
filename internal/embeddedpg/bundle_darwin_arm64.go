package embeddedpg

import "embed"

// bundleFS holds this platform's Postgres, once cmd/pgfetch has put it there.
// A clean clone embeds only the README, and that binary has no Postgres.
//
//go:embed bundle/darwin_arm64
var bundleFS embed.FS
