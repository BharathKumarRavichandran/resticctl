package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"resticctl/internal/action"
	"resticctl/internal/profile"
)

// RenamedMonitoringPath moves paths within the profile's monitoring directory.
// Explicit output paths outside that directory retain their configured location.
func RenamedMonitoringPath(configDir, oldName, newName, path string) string {
	if path == "" {
		return ""
	}
	root, err := filepath.Abs(filepath.Join(configDir, "monitoring", oldName))
	if err != nil {
		return path
	}
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return path
	}
	return filepath.Join(filepath.Dir(root), newName, relative)
}

func renameMonitoringConfig(document map[string]json.RawMessage, configDir, oldName, newName string) error {
	key := renameJSONKey(document, "monitoring")
	raw, ok := document[key]
	if !ok {
		return nil
	}
	var monitoring map[string]json.RawMessage
	if err := json.Unmarshal(raw, &monitoring); err != nil {
		return err
	}
	update := func(object map[string]json.RawMessage, field string) {
		key := renameJSONKey(object, field)
		var path string
		if json.Unmarshal(object[key], &path) != nil {
			return
		}
		expanded := os.ExpandEnv(path)
		if strings.HasPrefix(expanded, "~/") || strings.HasPrefix(expanded, `~\`) {
			if home, err := os.UserHomeDir(); err == nil {
				expanded = filepath.Join(home, expanded[2:])
			}
		}
		if !filepath.IsAbs(expanded) {
			return
		}
		renamed := RenamedMonitoringPath(configDir, oldName, newName, expanded)
		if renamed != expanded {
			object[key], _ = json.Marshal(renamed)
		}
	}
	update(monitoring, "status_file")
	update(monitoring, "prometheus_textfile")
	logsKey := renameJSONKey(monitoring, "logs")
	if raw, ok := monitoring[logsKey]; ok {
		var logs []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &logs); err != nil {
			return err
		}
		for _, log := range logs {
			var kind string
			if json.Unmarshal(log[renameJSONKey(log, "type")], &kind) == nil && kind == "file" {
				update(log, "path")
			}
		}
		monitoring[logsKey], _ = json.Marshal(logs)
	}
	document[key], _ = json.Marshal(monitoring)
	return nil
}

func monitoringRenameUpdates(configDir, oldName, newName string, monitoring profile.Monitoring) ([]renameUpdate, error) {
	var updates []renameUpdate
	root := filepath.Join(configDir, "monitoring", oldName)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if errors.Is(walkErr, os.ErrNotExist) && path == root {
			return nil
		}
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("monitoring file %s must be a regular file", path)
		}
		isStatus := path == monitoring.StatusFile
		for _, managedAction := range action.All() {
			isStatus = isStatus || path == profile.ActionStatusFile(monitoring.StatusFile, string(managedAction))
		}
		moveOnly := !isStatus && path != monitoring.PrometheusTextfile
		var data []byte
		if !moveOnly {
			var err error
			data, err = readRenameFile(path)
			if err != nil {
				return err
			}
		}
		if isStatus {
			var belongs bool
			var err error
			data, belongs, err = renameStatusIdentity(data, oldName, newName)
			if err != nil {
				return err
			}
			if !belongs {
				return fmt.Errorf("monitoring status %s has inconsistent profile identity", path)
			}
		} else if path == monitoring.PrometheusTextfile {
			data = relabelPrometheus(data, oldName, newName)
		}
		destination := RenamedMonitoringPath(configDir, oldName, newName, path)
		updates = append(updates, renameUpdate{source: path, destination: destination, content: data, moveOnly: moveOnly, description: "move monitoring " + path + " to " + destination})
		return nil
	})
	if err != nil {
		return nil, err
	}
	explicit, err := explicitMonitoringUpdates(configDir, oldName, newName, monitoring)
	return append(updates, explicit...), err
}

// explicitMonitoringUpdates relabels outputs configured outside the managed
// directory. They keep their paths, but their samples and status records
// belong to the renamed profile.
func explicitMonitoringUpdates(configDir, oldName, newName string, monitoring profile.Monitoring) ([]renameUpdate, error) {
	var updates []renameUpdate
	update := func(path string, relabel func([]byte) ([]byte, bool, error)) error {
		if path == "" || RenamedMonitoringPath(configDir, oldName, newName, path) != path {
			return nil
		}
		data, err := readRenameFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		relabeled, changed, err := relabel(data)
		if err != nil {
			return fmt.Errorf("cannot relabel monitoring output %s: %w", path, err)
		}
		if changed {
			updates = append(updates, renameUpdate{source: path, destination: path, content: relabeled, description: "relabel monitoring " + path})
		}
		return nil
	}
	err := update(monitoring.PrometheusTextfile, func(data []byte) ([]byte, bool, error) {
		relabeled := relabelPrometheus(data, oldName, newName)
		return relabeled, !bytes.Equal(relabeled, data), nil
	})
	statusFiles := []string{monitoring.StatusFile}
	for _, managedAction := range action.All() {
		statusFiles = append(statusFiles, profile.ActionStatusFile(monitoring.StatusFile, string(managedAction)))
	}
	for _, path := range statusFiles {
		if err != nil {
			break
		}
		err = update(path, func(data []byte) ([]byte, bool, error) {
			return renameStatusIdentity(data, oldName, newName)
		})
	}
	return updates, err
}

// relabelPrometheus moves resticctl samples to the new profile and drops stale
// samples left under that name, leaving other exporters' lines untouched.
func relabelPrometheus(data []byte, oldName, newName string) []byte {
	oldLabel, newLabel := `{profile="`+oldName+`",`, `{profile="`+newName+`",`
	var result strings.Builder
	for _, line := range strings.SplitAfter(string(data), "\n") {
		if index := strings.IndexByte(line, '{'); strings.HasPrefix(line, "resticctl_") && index >= 0 {
			switch labels := line[index:]; {
			case strings.HasPrefix(labels, newLabel):
				continue
			case strings.HasPrefix(labels, oldLabel):
				line = line[:index] + newLabel + labels[len(oldLabel):]
			}
		}
		result.WriteString(line)
	}
	return []byte(result.String())
}
