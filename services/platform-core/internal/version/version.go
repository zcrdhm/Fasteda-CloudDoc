// Package version carries the server release version and build id.
// Both are overridden at link time by packaging/package.sh and the Makefile:
//
//	-X github.com/fasteda/drive/internal/version.Version=1.1.0
//	-X github.com/fasteda/drive/internal/version.BuildID=<source fingerprint>
package version

// Version is the Fasteda Drive server release version.
var Version = "1.1.0"

// BuildID fingerprints the sources a binary was built from ("dev" for a plain `go build`).
var BuildID = "dev"

// String returns "1.1.0 (build abc123)".
func String() string {
	return Version + " (build " + BuildID + ")"
}
