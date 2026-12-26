// Package version holds build information, set at link time by the Makefile.
package version

// These are overridden with -ldflags "-X packrat/internal/version.Version=…".
var (
	Version = "0.0.0-dev"
	Commit  = "unknown"
)
