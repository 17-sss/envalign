//go:build !linux

package cli

import (
	"fmt"
	"os"
)

// fileACL is a no-op placeholder on non-Linux targets (Go's standard library
// without cgo does not expose macOS NFSv4 ACLs or Windows DACLs).
type fileACL struct{}

func readFDACL(*os.File) (fileACL, error) {
	return fileACL{}, nil
}

func sameFileACL(fileACL, fileACL) bool {
	return true
}

func stripExtendedACL(*os.File, string) error {
	return nil
}

func preserveTempModeAndACL(f *os.File, mode os.FileMode, _ fileACL, targetPath string) (fileACL, error) {
	if err := f.Chmod(mode); err != nil {
		return fileACL{}, fmt.Errorf("chmod temp file for %s: %w", targetPath, err)
	}
	return fileACL{}, nil
}

func (h *dirHandle) readEntryACLIfSame(string, os.FileInfo) (fileACL, error) {
	return fileACL{}, nil
}
