//go:build !((linux && (amd64 || arm64)) || (darwin && (amd64 || arm64)) || (windows && amd64))

package embeddedpg

import "embed"

// bundleFS is empty: there is no Postgres build for this platform.
var bundleFS embed.FS
