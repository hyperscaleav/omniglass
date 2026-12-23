package embeddedpg

import "strings"

// PostgresVersion is the one Postgres build Omniglass bundles: the version of
// the zonky embedded-postgres-binaries artifacts on Maven Central. cmd/pgfetch
// reads it to fetch the build, and the server reads it to find what was
// bundled and to refuse data written by another major. Moving to a new major
// strands every install's data until #3946 ships, so only the numbers after
// the first dot may change here until then.
const PostgresVersion = "18.7.0"

// Artifact is one platform's Postgres build on Maven Central.
type Artifact struct {
	// Classifier is the platform part of the artifact's name.
	Classifier string
	// SHA256 is the hash of the jar, which cmd/pgfetch refuses to differ from.
	SHA256 string
}

// Artifacts is the build for each platform Omniglass bundles Postgres on, by
// "GOOS/GOARCH". A platform with no entry has no upstream build.
var Artifacts = map[string]Artifact{
	"linux/amd64":   {"linux-amd64", "10a1954a80519c634b59a9c452c3a4c5ea24c409fa0a65ba28b76f36157edecc"},
	"linux/arm64":   {"linux-arm64v8", "762b7e43792918748e1e19c027f3ea2b294e8574c58a110faeef0e239affac0f"},
	"darwin/amd64":  {"darwin-amd64", "b30057b89dcf6d9c45b22d1f9acddd1a0c8999193d00e7fad8058b6863c6620b"},
	"darwin/arm64":  {"darwin-arm64v8", "42b3812af4fd991ba3b06378590069b082a5912c77ee35b54b25800fcfc52af1"},
	"windows/amd64": {"windows-amd64", "789d0261833f6c1fc9ea9e0a882ba5ef5d49366144516a44ed6fd7461d08c3f8"},
}

// Major is the major version of a Postgres version ("18" for "18.7.0").
func Major(version string) string {
	major, _, _ := strings.Cut(version, ".")
	return major
}

// BundleName is the name a bundled build is embedded under. It carries the
// version, so a build fetched for an older pin is not mistaken for this one.
func BundleName(version string) string { return "postgres-" + version + ".txz" }
