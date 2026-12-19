//go:build linux

package cli

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	posixACLAccessXattr  = "system.posix_acl_access"
	posixACLXattrVersion = 2
	aclTagUser           = 0x02
	aclTagGroup          = 0x08
	aclTagMask           = 0x10
)

type fileACL struct {
	supported bool
	extended  bool
	raw       []byte
}

func hasExtendedPOSIXACL(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	if len(raw) < 4 || (len(raw)-4)%8 != 0 {
		// Treat unrecognized non-empty ACL blobs conservatively as extended.
		return true
	}
	if binary.LittleEndian.Uint32(raw[:4]) != posixACLXattrVersion {
		return true
	}
	for off := 4; off < len(raw); off += 8 {
		tag := binary.LittleEndian.Uint16(raw[off : off+2])
		if tag == aclTagUser || tag == aclTagGroup || tag == aclTagMask {
			return true
		}
	}
	return false
}

func sameFileACL(a, b fileACL) bool {
	if !a.extended && !b.extended {
		return true
	}
	if a.extended != b.extended {
		return false
	}
	return bytes.Equal(a.raw, b.raw)
}

func readFDACL(f *os.File) (fileACL, error) {
	namePtr, err := syscall.BytePtrFromString(posixACLAccessXattr)
	if err != nil {
		return fileACL{}, err
	}
	conn, err := f.SyscallConn()
	if err != nil {
		return fileACL{}, err
	}

	var result fileACL
	var opErr error
	ctrlErr := conn.Control(func(fd uintptr) {
		for attempt := 0; attempt < 4; attempt++ {
			var size uintptr
			err := ignoringEINTR(func() error {
				r1, _, errno := syscall.Syscall6(
					syscall.SYS_FGETXATTR,
					fd,
					uintptr(unsafe.Pointer(namePtr)),
					0,
					0,
					0,
					0,
				)
				if errno != 0 {
					return errno
				}
				size = r1
				return nil
			})
			if err != nil {
				if errors.Is(err, syscall.ENODATA) {
					result = fileACL{supported: true, extended: false}
					return
				}
				if errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOSYS) {
					result = fileACL{supported: false, extended: false}
					return
				}
				opErr = err
				return
			}
			if size == 0 {
				result = fileACL{supported: true, extended: false}
				return
			}

			buf := make([]byte, size)
			var n uintptr
			err = ignoringEINTR(func() error {
				r1, _, errno := syscall.Syscall6(
					syscall.SYS_FGETXATTR,
					fd,
					uintptr(unsafe.Pointer(namePtr)),
					uintptr(unsafe.Pointer(&buf[0])),
					uintptr(len(buf)),
					0,
					0,
				)
				if errno != 0 {
					return errno
				}
				n = r1
				return nil
			})
			runtime.KeepAlive(buf)
			if err != nil {
				if errors.Is(err, syscall.ERANGE) {
					continue
				}
				if errors.Is(err, syscall.ENODATA) {
					result = fileACL{supported: true, extended: false}
					return
				}
				if errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOSYS) {
					result = fileACL{supported: false, extended: false}
					return
				}
				opErr = err
				return
			}
			raw := append([]byte(nil), buf[:n]...)
			result = fileACL{
				supported: true,
				extended:  hasExtendedPOSIXACL(raw),
				raw:       raw,
			}
			return
		}
		opErr = syscall.ERANGE
	})
	runtime.KeepAlive(namePtr)
	if ctrlErr != nil {
		return fileACL{}, ctrlErr
	}
	if opErr != nil {
		return fileACL{}, opErr
	}
	return result, nil
}

func stripExtendedACL(f *os.File, targetPath string) error {
	namePtr, err := syscall.BytePtrFromString(posixACLAccessXattr)
	if err != nil {
		return err
	}
	conn, err := f.SyscallConn()
	if err != nil {
		return err
	}

	var opErr error
	ctrlErr := conn.Control(func(fd uintptr) {
		err := ignoringEINTR(func() error {
			_, _, errno := syscall.Syscall(
				syscall.SYS_FREMOVEXATTR,
				fd,
				uintptr(unsafe.Pointer(namePtr)),
				0,
			)
			if errno != 0 {
				return errno
			}
			return nil
		})
		if err != nil && !errors.Is(err, syscall.ENODATA) && !errors.Is(err, syscall.EOPNOTSUPP) && !errors.Is(err, syscall.ENOSYS) {
			opErr = err
		}
	})
	runtime.KeepAlive(namePtr)
	if ctrlErr != nil {
		return fmt.Errorf("remove inherited POSIX ACL for %s: %w", targetPath, ctrlErr)
	}
	if opErr != nil {
		return fmt.Errorf("remove inherited POSIX ACL for %s: %w", targetPath, opErr)
	}

	after, err := readFDACL(f)
	if err != nil {
		return fmt.Errorf("verify POSIX ACL removal for %s: %w", targetPath, err)
	}
	if after.extended {
		return fmt.Errorf("could not remove inherited POSIX ACL for %s; aborting", targetPath)
	}
	return nil
}

func applyFDACL(f *os.File, acl fileACL, targetPath string) error {
	if len(acl.raw) == 0 {
		return fmt.Errorf("restore POSIX ACL for %s: empty ACL data", targetPath)
	}
	namePtr, err := syscall.BytePtrFromString(posixACLAccessXattr)
	if err != nil {
		return err
	}
	conn, err := f.SyscallConn()
	if err != nil {
		return err
	}

	var opErr error
	ctrlErr := conn.Control(func(fd uintptr) {
		err := ignoringEINTR(func() error {
			_, _, errno := syscall.Syscall6(
				syscall.SYS_FSETXATTR,
				fd,
				uintptr(unsafe.Pointer(namePtr)),
				uintptr(unsafe.Pointer(&acl.raw[0])),
				uintptr(len(acl.raw)),
				0,
				0,
			)
			if errno != 0 {
				return errno
			}
			return nil
		})
		if err != nil {
			opErr = err
		}
	})
	runtime.KeepAlive(namePtr)
	runtime.KeepAlive(acl.raw)
	if ctrlErr != nil {
		return fmt.Errorf("restore POSIX ACL for %s: %w", targetPath, ctrlErr)
	}
	if opErr != nil {
		return fmt.Errorf("restore POSIX ACL for %s: %w", targetPath, opErr)
	}
	return nil
}

// preserveTempModeAndACL establishes exact POSIX mode and access ACL
// equivalence on the temporary file before publication. When wantACL has an
// extended ACL, it applies the ACL directly (atomically setting st_mode too)
// so owning-group bits are never widened without the ACL mask/entries. When
// wantACL has no extended ACL, it strips any inherited default ACL before
// calling Chmod(mode).
func preserveTempModeAndACL(f *os.File, mode os.FileMode, wantACL fileACL, targetPath string) (fileACL, error) {
	if wantACL.extended {
		if err := applyFDACL(f, wantACL, targetPath); err != nil {
			return fileACL{}, err
		}
		afterInfo, err := f.Stat()
		if err != nil {
			return fileACL{}, fmt.Errorf("stat temp file after ACL restore for %s: %w", targetPath, err)
		}
		if afterInfo.Mode().Perm() != mode {
			return fileACL{}, fmt.Errorf("preserved POSIX ACL mode %#o does not match expected %#o for %s", afterInfo.Mode().Perm(), mode, targetPath)
		}
		afterACL, err := readFDACL(f)
		if err != nil {
			return fileACL{}, fmt.Errorf("verify restored POSIX ACL for %s: %w", targetPath, err)
		}
		if !sameFileACL(wantACL, afterACL) {
			return fileACL{}, fmt.Errorf("restored POSIX ACL does not match original for %s", targetPath)
		}
		return afterACL, nil
	}

	if err := stripExtendedACL(f, targetPath); err != nil {
		return fileACL{}, err
	}
	if err := f.Chmod(mode); err != nil {
		return fileACL{}, fmt.Errorf("chmod temp file for %s: %w", targetPath, err)
	}
	afterInfo, err := f.Stat()
	if err != nil {
		return fileACL{}, fmt.Errorf("stat temp file for %s: %w", targetPath, err)
	}
	if afterInfo.Mode().Perm() != mode {
		return fileACL{}, fmt.Errorf("applied permissions %#o do not match expected %#o for %s", afterInfo.Mode().Perm(), mode, targetPath)
	}
	afterACL, err := readFDACL(f)
	if err != nil {
		return fileACL{}, fmt.Errorf("verify POSIX ACL state for %s: %w", targetPath, err)
	}
	if afterACL.extended {
		return fileACL{}, fmt.Errorf("unexpected extended POSIX ACL present on temp file for %s; aborting", targetPath)
	}
	return afterACL, nil
}

func (h *dirHandle) readEntryACLIfSame(base string, expected os.FileInfo) (fileACL, error) {
	var fd int
	err := ignoringEINTR(func() error {
		var openErr error
		fd, openErr = syscall.Openat(h.fd, base, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		return openErr
	})
	if err != nil {
		if errors.Is(err, syscall.ENOENT) {
			return fileACL{}, fmt.Errorf("%s was removed while envalign was running; aborting", base)
		}
		if errors.Is(err, syscall.ELOOP) {
			return fileACL{}, fmt.Errorf("%s became a symlink while envalign was running; aborting", base)
		}
		return fileACL{}, err
	}
	f := os.NewFile(uintptr(fd), base)
	defer func() {
		_ = f.Close()
	}()

	info, err := f.Stat()
	if err != nil {
		return fileACL{}, err
	}
	if !info.Mode().IsRegular() {
		return fileACL{}, fmt.Errorf("%s is not a regular file; aborting", base)
	}
	if expected != nil && !os.SameFile(expected, info) {
		return fileACL{}, fmt.Errorf("%s was replaced while envalign was running; aborting to avoid overwriting concurrent changes", base)
	}
	if expected != nil && !sameFileOwner(expected, info) {
		return fileACL{}, fmt.Errorf("%s ownership changed while envalign was running; aborting", base)
	}
	if expected != nil && info.Mode().Perm() != expected.Mode().Perm() {
		return fileACL{}, fmt.Errorf("%s permissions changed while envalign was running; aborting", base)
	}
	return readFDACL(f)
}
