// Package profiles holds the simulation profiles the lab ships (ADR-4178): one
// YAML file for each simulated component, named for its profile. sim/profile
// reads them; nothing here does more than carry the files.
package profiles

import "embed"

// Files are the shipped profiles.
//
//go:embed *.yaml
var Files embed.FS
