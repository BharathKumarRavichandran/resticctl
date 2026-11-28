package profile

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"resticctl/internal/target"
)

func ValidateName(name string) error {
	lower := strings.ToLower(name)
	if !isPortableName(name) || strings.HasSuffix(lower, ".private") || strings.HasSuffix(lower, ".credentials") {
		return fmt.Errorf("invalid profile name: %s", name)
	}
	return nil
}

func List(configDir string) ([]string, error) {
	entries, err := os.ReadDir(configDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("cannot list profiles in %s: %w", configDir, err)
	}
	var profiles []string
	for _, entry := range entries {
		name := entry.Name()
		profileName, ok := strings.CutSuffix(name, ".json")
		if entry.Type().IsRegular() && ok && ValidateName(profileName) == nil {
			profiles = append(profiles, profileName)
		}
	}
	sort.Strings(profiles)
	return profiles, nil
}

func isPortableName(name string) bool { return target.ValidName(name) }
