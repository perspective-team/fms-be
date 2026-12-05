// Package version exposes the build identity of the binary.
package version

// Commit is set at build time with -ldflags "-X .../internal/version.Commit=<sha>".
var Commit string

// String returns the commit the binary was built from, or "dev" for local builds.
func String() string {
	if Commit == "" {
		return "dev"
	}
	return Commit
}
