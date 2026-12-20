//go:build !windows

package cli

func isExpectedOpenDirRenameBlock(err error) bool {
	return false
}
