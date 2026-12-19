//go:build !unix

package cli

import "os"

type fileOwner struct {
	known bool
	uid   int
	gid   int
}

func extractFileOwner(os.FileInfo) fileOwner {
	return fileOwner{}
}

func sameFileOwner(os.FileInfo, os.FileInfo) bool {
	return true
}

func preserveTempOwnership(*os.File, fileOwner, string) error {
	return nil
}

func openInputReadOnly(path string) (*os.File, error) {
	return os.Open(path)
}
