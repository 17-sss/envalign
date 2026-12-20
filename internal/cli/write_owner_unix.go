//go:build unix

package cli

import (
	"fmt"
	"os"
	"syscall"
)

type fileOwner struct {
	known bool
	uid   int
	gid   int
}

func extractFileOwner(info os.FileInfo) fileOwner {
	if info == nil {
		return fileOwner{}
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return fileOwner{}
	}
	return fileOwner{
		known: true,
		uid:   int(st.Uid),
		gid:   int(st.Gid),
	}
}

func sameFileOwner(a, b os.FileInfo) bool {
	oa := extractFileOwner(a)
	ob := extractFileOwner(b)
	if !oa.known || !ob.known {
		return oa.known == ob.known
	}
	return oa.uid == ob.uid && oa.gid == ob.gid
}

// preserveTempOwnership restores the existing target's Unix UID/GID on the
// still-0600 temporary file before any broader permission bits are applied.
// If ownership cannot be restored (e.g. setgid directory with a different group
// the caller cannot assign), it returns an error so replacement aborts safely.
func preserveTempOwnership(tmpFile *os.File, want fileOwner, targetPath string) error {
	if !want.known {
		return nil
	}
	curInfo, err := tmpFile.Stat()
	if err != nil {
		return fmt.Errorf("stat temp file ownership for %s: %w", targetPath, err)
	}
	cur := extractFileOwner(curInfo)
	if !cur.known {
		return fmt.Errorf("cannot verify temp file ownership for %s; aborting", targetPath)
	}
	if cur.uid == want.uid && cur.gid == want.gid {
		return nil
	}
	setUID := -1
	if cur.uid != want.uid {
		setUID = want.uid
	}
	setGID := -1
	if cur.gid != want.gid {
		setGID = want.gid
	}
	if err := tmpFile.Chown(setUID, setGID); err != nil {
		return fmt.Errorf("preserve ownership (uid=%d, gid=%d) for %s: %w", want.uid, want.gid, targetPath, err)
	}
	afterInfo, err := tmpFile.Stat()
	if err != nil {
		return fmt.Errorf("verify preserved ownership for %s: %w", targetPath, err)
	}
	after := extractFileOwner(afterInfo)
	if !after.known || after.uid != want.uid || after.gid != want.gid {
		return fmt.Errorf("preserve ownership (uid=%d, gid=%d) for %s failed: got uid=%d, gid=%d", want.uid, want.gid, targetPath, after.uid, after.gid)
	}
	return nil
}

func openInputReadOnly(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
