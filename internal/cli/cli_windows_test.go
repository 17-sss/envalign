//go:build windows

package cli

import (
	"errors"
	"os"
	"syscall"
)

const (
	winErrAccessDenied     syscall.Errno = 5
	winErrSharingViolation syscall.Errno = 32
	winErrLockViolation    syscall.Errno = 33
)

func isExpectedOpenDirRenameBlock(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == winErrAccessDenied || errno == winErrSharingViolation || errno == winErrLockViolation
	}
	return false
}
