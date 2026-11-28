//go:build !windows

package profile

import (
	"os"
	"path/filepath"
)

func platformConfigDir() string {
	if value := os.Getenv("XDG_CONFIG_HOME"); value != "" {
		return filepath.Join(value, "resticctl")
	}
	return ""
}
