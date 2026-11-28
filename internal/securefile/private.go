package securefile

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// ErrTooLarge reports a private file larger than the caller's limit.
var ErrTooLarge = errors.New("file exceeds size limit")

// OpenRegular opens path without blocking on FIFOs or devices and confirms,
// on the opened handle, that it is a regular file.
func OpenRegular(path, label string) (*os.File, os.FileInfo, error) {
	file, err := openNonBlocking(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, notFoundError{message: fmt.Sprintf("%s file not found: %s", label, path), cause: err}
	}
	if err != nil {
		return nil, nil, fmt.Errorf("cannot open %s file %s: %w", label, path, err)
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, nil, fmt.Errorf("cannot inspect %s file %s: %w", label, path, err)
	}
	if !info.Mode().IsRegular() {
		file.Close()
		return nil, nil, fmt.Errorf("%s file is not a regular file: %s", label, path)
	}
	return file, info, nil
}

type notFoundError struct {
	message string
	cause   error
}

func (err notFoundError) Error() string { return err.message }
func (err notFoundError) Unwrap() error { return err.cause }

// OpenPrivate is OpenRegular that also requires the file to be accessible
// only by the current user. Every check uses the opened handle, so reading
// from it cannot observe a file swapped in after the checks.
func OpenPrivate(path, label string) (*os.File, os.FileInfo, error) {
	file, info, err := OpenRegular(path, label)
	if err != nil {
		return nil, nil, err
	}
	if err := OwnerOnly(file, info, path, label); err != nil {
		file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

// ReadPrivate returns at most limit bytes from a file that passes OpenPrivate.
// The caller owns and should clear the result.
func ReadPrivate(path, label string, limit int64) ([]byte, error) {
	file, _, err := OpenPrivate(path, label)
	if err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(file, limit+1))
	if err := errors.Join(readErr, file.Close()); err != nil {
		clear(data)
		return nil, fmt.Errorf("cannot read %s file %s: %w", label, path, err)
	}
	if int64(len(data)) > limit {
		clear(data)
		return nil, fmt.Errorf("%s file %s: %w", label, path, ErrTooLarge)
	}
	return data, nil
}
