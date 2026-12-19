package envalign

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var embeddedVersion string

// BuildVersion may be overridden at build time with -ldflags.
var BuildVersion string

// Version returns the canonical SemVer string for envalign without a leading "v".
func Version() string {
	if v := strings.TrimSpace(BuildVersion); v != "" {
		return strings.TrimPrefix(v, "v")
	}
	return strings.TrimSpace(embeddedVersion)
}
