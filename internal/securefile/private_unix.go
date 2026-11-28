//go:build !windows

package securefile

import (
	"fmt"
	"os"
	"syscall"
)

func openNonBlocking(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}

// OwnerOnly reports whether only the current user can access the opened file.
func OwnerOnly(_ *os.File, info os.FileInfo, path, label string) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot inspect owner of %s file: %s", label, path)
	}
	if stat.Uid != uint32(os.Getuid()) {
		return fmt.Errorf("%s file is not owned by the current user: %s", label, path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s file must not be accessible by group or others: %s", label, path)
	}
	return nil
}
