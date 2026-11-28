//go:build !windows

package securefile

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// Protect restricts path to its owner. It changes the opened file rather than
// the path, so a symbolic link cannot redirect the change to another file.
func Protect(path string) error {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) {
		return fmt.Errorf("refusing to protect a symbolic link: %s", path)
	}
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		return errors.Join(err, file.Close())
	}
	mode := os.FileMode(0o600)
	if info.IsDir() {
		mode = 0o700
	}
	return errors.Join(file.Chmod(mode), file.Close())
}
