package envalign

import (
	"os"
	"strings"
	"testing"
)

func TestVersionMatchesEmbeddedVERSIONFile(t *testing.T) {
	raw, err := os.ReadFile("VERSION")
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}
	want := strings.TrimSpace(string(raw))
	if got := Version(); got != want {
		t.Fatalf("Version() = %q, want %q", got, want)
	}
}

func TestVersionBuildOverrideStripsLeadingV(t *testing.T) {
	prev := BuildVersion
	t.Cleanup(func() { BuildVersion = prev })

	BuildVersion = "v1.2.3"
	if got := Version(); got != "1.2.3" {
		t.Fatalf("Version() = %q, want %q", got, "1.2.3")
	}
}
