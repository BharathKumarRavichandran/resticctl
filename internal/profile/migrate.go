package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"strings"

	"resticctl/internal/configlock"
)

// ForCopyTarget returns a profile configured to address a copy destination as
// its primary repository.
func ForCopyTarget(value Profile, targetName string) (Profile, error) {
	target, ok := value.Copies[targetName]
	if !ok {
		return Profile{}, fmt.Errorf("profile %s has no copy target %q", value.Name, targetName)
	}
	value.Repository = target.Repository
	value.Credentials = Credentials{
		Environment: target.Credentials.Environment,
		Password:    target.Credentials.Password,
	}
	value.PrivateFile = ""
	return value, nil
}

// Cutover promotes a copy target and retains the former repository as a
// rollback copy target. Source private overlays require manual cutover to
// preserve database deployment overrides.
func Cutover(configDir, name, targetName string) (string, error) {
	return cutover(configDir, name, targetName, nil)
}

// CutoverVerified rejects configuration changes since the supplied profile was
// verified, before promoting the destination.
func CutoverVerified(configDir, name, targetName string, verified Profile) (string, error) {
	return cutover(configDir, name, targetName, &verified)
}

func cutover(configDir, name, targetName string, verified *Profile) (string, error) {
	if err := ValidateName(name); err != nil {
		return "", err
	}
	rollbackName := "rollback-" + targetName
	if !isPortableName(rollbackName) {
		return "", errors.New("migration target name cannot form a valid rollback copy target name")
	}
	profilePath := filepath.Join(configDir, name+".json")
	err := configlock.With(profilePath+".lock", func() error {
		value, err := Load(configDir, name)
		if err != nil {
			return err
		}
		if verified != nil && !reflect.DeepEqual(value, *verified) {
			return errors.New("profile configuration changed after migration verification; verify again before cutover")
		}
		target, ok := value.Copies[targetName]
		if !ok {
			return fmt.Errorf("profile %s has no copy target %q", name, targetName)
		}
		if value.PrivateFile != "" {
			return errors.New("migration cutover requires inline source credentials; private overlays must be cut over manually")
		}
		if _, exists := value.Copies[rollbackName]; exists {
			return fmt.Errorf("rollback copy target %q already exists", rollbackName)
		}
		for configuredName, configured := range value.Copies {
			if configuredName != targetName && sameRepository(configured.Repository, target.Repository) {
				return fmt.Errorf("copy target %q already uses the migration destination", configuredName)
			}
		}

		document, err := writableDocument(profilePath)
		if err != nil {
			return err
		}
		original := cloneDocument(document)
		if document[matchingJSONKey(document, "credentials")] == nil {
			return errors.New("migration cutover requires credentials to be declared by the selected profile")
		}
		var copies map[string]json.RawMessage
		if raw := document[matchingJSONKey(document, "copies")]; raw != nil {
			if err := json.Unmarshal(raw, &copies); err != nil {
				return fmt.Errorf("cannot decode copies: %w", err)
			}
		}
		if copies == nil {
			copies = make(map[string]json.RawMessage)
		}
		if _, declared := copies[targetName]; !declared {
			return fmt.Errorf("migration cutover requires copy target %q to be declared by the selected profile", targetName)
		}
		promoted, err := declaredCopyTarget(configDir, name, targetName)
		if err != nil {
			return err
		}
		for configuredName := range copies {
			if strings.EqualFold(configuredName, rollbackName) {
				return fmt.Errorf("rollback copy target %q is already declared", rollbackName)
			}
		}
		delete(copies, targetName)
		if value.Parent != "" {
			copies[targetName] = json.RawMessage("null")
		}
		rollback := CopyTarget{
			Repository:  value.Repository,
			Credentials: RepositoryCredentials{Environment: value.Credentials.Environment, Password: value.Credentials.Password},
		}
		encodedRollback, err := json.Marshal(rollback)
		if err != nil {
			return err
		}
		copies[rollbackName] = encodedRollback
		encodedCopies, err := json.Marshal(copies)
		if err != nil {
			return err
		}
		// Promote the declared target fields rather than its merged values, so a
		// private_file overlay stays the only place that holds its secrets.
		for _, field := range []string{"repository", "credentials", "private_file"} {
			key := matchingJSONKey(document, field)
			if raw, ok := promoted[matchingJSONKey(promoted, field)]; ok {
				document[key] = raw
			} else {
				delete(document, key)
			}
		}
		document[matchingJSONKey(document, "copies")] = encodedCopies
		if err := writeDocument(profilePath, document); err != nil {
			return err
		}
		promotedProfile, err := Load(configDir, name)
		if err == nil && (promotedProfile.Repository != target.Repository ||
			!reflect.DeepEqual(promotedProfile.Credentials.Password, target.Credentials.Password) ||
			!maps.Equal(promotedProfile.Credentials.Environment, target.Credentials.Environment)) {
			err = errors.New("promoted repository or credentials differ from the copy target")
		}
		if err != nil {
			restoreErr := writeDocument(profilePath, original)
			return errors.Join(fmt.Errorf("cutover produced an invalid profile: %w", err), restoreErr)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return rollbackName, nil
}

// declaredCopyTarget returns the target's fields after inheritance but before
// its private_file overlay is merged in.
func declaredCopyTarget(configDir, name, targetName string) (map[string]json.RawMessage, error) {
	merged, err := resolveDocument(configDir, name, nil)
	if err != nil {
		return nil, err
	}
	var copies map[string]json.RawMessage
	if err := json.Unmarshal(merged[matchingJSONKey(merged, "copies")], &copies); err != nil {
		return nil, fmt.Errorf("cannot decode copies: %w", err)
	}
	var declared map[string]json.RawMessage
	if err := json.Unmarshal(copies[targetName], &declared); err != nil {
		return nil, fmt.Errorf("cannot decode copy target %q: %w", targetName, err)
	}
	return declared, nil
}

func cloneDocument(document map[string]json.RawMessage) map[string]json.RawMessage {
	result := make(map[string]json.RawMessage, len(document))
	for key, value := range document {
		result[key] = append(json.RawMessage(nil), value...)
	}
	return result
}
