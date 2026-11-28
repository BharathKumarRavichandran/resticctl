package profile

import (
	"fmt"
	"io"

	"resticctl/internal/securefile"
)

func ensurePrivateFile(path, label string) error {
	file, _, err := securefile.OpenPrivate(path, label)
	if err != nil {
		return err
	}
	return file.Close()
}

// readRegularFile also returns whether the file was private when read, so a
// caller that only learns from the contents that privacy is required checks
// the same file it read.
func readRegularFile(path, label string) (data []byte, notPrivate error, err error) {
	file, info, err := securefile.OpenRegular(path, label)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	notPrivate = securefile.OwnerOnly(file, info, path, label)
	if data, err = io.ReadAll(file); err != nil {
		return nil, nil, fmt.Errorf("cannot load %s %s: %w", label, path, err)
	}
	return data, notPrivate, nil
}
