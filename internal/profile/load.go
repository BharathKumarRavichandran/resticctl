package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"resticctl/internal/cronexpr"
)

func Load(configDir, name string) (Profile, error) {
	configDir, err := filepath.Abs(configDir)
	if err != nil {
		return Profile{}, fmt.Errorf("cannot resolve profile directory: %w", err)
	}
	if err := ValidateName(name); err != nil {
		return Profile{}, err
	}
	configured, err := resolve(configDir, name, nil)
	if err != nil {
		return Profile{}, err
	}
	backupProfile := configured.profile(name)
	profilePath := filepath.Join(configDir, name+".json")
	base := filepath.Dir(profilePath)
	if err := bindProfileCredentials(&backupProfile, base); err != nil {
		return Profile{}, err
	}
	if err := normalizeProfileSources(&backupProfile, base); err != nil {
		return Profile{}, err
	}
	if err := validateProfileArguments(backupProfile); err != nil {
		return Profile{}, err
	}
	if err := normalizeProfileSchedules(&backupProfile); err != nil {
		return Profile{}, err
	}
	if err := validateMonitoring(&backupProfile, base); err != nil {
		return Profile{}, err
	}
	if err := validateRuntime(&backupProfile, base); err != nil {
		return Profile{}, err
	}
	return backupProfile, nil
}

func bindProfileCredentials(backupProfile *Profile, base string) error {
	if backupProfile.PrivateFile != "" {
		if err := validateRepositoryCredentialFields(&backupProfile.Credentials, base, "credentials", false); err != nil {
			return err
		}
		privatePath, expandErr := expandPath(backupProfile.PrivateFile, base)
		if expandErr != nil {
			return fmt.Errorf("invalid private_file: %w", expandErr)
		}
		backupProfile.PrivateFile = privatePath
		if err := bindPrivateConfig(backupProfile, privatePath); err != nil {
			return err
		}
	} else if err := validateRepositoryCredentials(&backupProfile.Credentials, base, "credentials"); err != nil {
		return errors.New("set private_file or valid inline credentials: " + err.Error())
	}
	return nil
}

func normalizeProfileSources(backupProfile *Profile, base string) error {
	if backupProfile.Repository == "" {
		return errors.New("repository must be a non-empty string")
	}
	if err := loadCopyTargets(backupProfile, base); err != nil {
		return err
	}
	if strings.ContainsRune(backupProfile.Repository, 0) {
		return errors.New("repository must not contain NUL bytes")
	}

	for index, path := range backupProfile.BackupPaths {
		if path == "" {
			return errors.New("backup_paths must not contain empty strings")
		}
		expanded, expandErr := expandPath(path, base)
		if expandErr != nil {
			return fmt.Errorf("invalid backup_paths entry: %w", expandErr)
		}
		backupProfile.BackupPaths[index] = expanded
	}
	if err := validateStream(*backupProfile); err != nil {
		return err
	}
	if err := normalizeConnections(backupProfile, base); err != nil {
		return err
	}

	names := make(map[string]struct{})
	for index := range backupProfile.SQLiteDatabases {
		database := &backupProfile.SQLiteDatabases[index]
		if !isPortableName(database.Name) {
			return fmt.Errorf("invalid SQLite backup name: %s", database.Name)
		}
		normalized := strings.ToLower(database.Name)
		if _, exists := names[normalized]; exists {
			return fmt.Errorf("duplicate SQLite backup name: %s", database.Name)
		}
		names[normalized] = struct{}{}
		if database.Path == "" {
			return fmt.Errorf("SQLite database path is missing: %s", database.Name)
		}
		expanded, err := expandPath(database.Path, base)
		if err != nil {
			return fmt.Errorf("invalid SQLite database path: %w", err)
		}
		database.Path = expanded
	}
	if err := validateExternalDatabases(backupProfile, base); err != nil {
		return err
	}
	if err := validateDatabaseArtifacts(*backupProfile); err != nil {
		return err
	}
	if backupProfile.DatabaseConcurrency <= 0 {
		return errors.New("databases.concurrency must be a positive integer (legacy: database_concurrency)")
	}
	if err := validateDatabaseEnvironmentNames(backupProfile); err != nil {
		return err
	}
	return nil
}

func validateProfileArguments(backupProfile Profile) error {
	argumentLists := []struct {
		name, command string
		values        []string
	}{
		{"restic_args", "", backupProfile.ResticArgs},
		{"backup_args", "backup", backupProfile.BackupArgs},
		{"forget_args", "forget", backupProfile.ForgetArgs},
		{"check_args", "check", backupProfile.CheckArgs},
	}
	for _, list := range argumentLists {
		for _, value := range list.values {
			if value == "" || strings.ContainsRune(value, 0) {
				return fmt.Errorf("%s must not contain empty strings or NUL bytes", list.name)
			}
			if IsReservedCommandOption(value, list.command) {
				return fmt.Errorf("%s must not override repository or password options: %s", list.name, value)
			}
			if list.name == "backup_args" && IsDryRunOption(value) {
				return fmt.Errorf("backup_args must not set workflow-owned dry-run option: %s", value)
			}
			if list.name == "backup_args" && IsStreamingOption(value) {
				return fmt.Errorf("backup_args must not set workflow-owned streaming option: %s", value)
			}
		}
	}
	for _, tag := range backupProfile.Tags {
		if tag == "" || strings.ContainsRune(tag, 0) {
			return errors.New("tags must not contain empty strings or NUL bytes")
		}
	}
	commandNames := make([]string, 0, len(backupProfile.Commands))
	for name := range backupProfile.Commands {
		commandNames = append(commandNames, name)
	}
	sort.Strings(commandNames)
	for _, name := range commandNames {
		command := backupProfile.Commands[name]
		if !IsSupportedResticCommand(name) {
			return fmt.Errorf("commands contains unsupported Restic command %q", name)
		}
		for _, value := range command.Args {
			if value == "" || strings.ContainsRune(value, 0) {
				return fmt.Errorf("commands.%s.args must not contain empty strings or NUL bytes", name)
			}
			if IsReservedCommandOption(value, name) {
				return fmt.Errorf("commands.%s.args must not override repository or password options: %s", name, value)
			}
			if name == "backup" && IsDryRunOption(value) {
				return fmt.Errorf("commands.backup.args must not set workflow-owned dry-run option: %s", value)
			}
			if name == "backup" && IsStreamingOption(value) {
				return fmt.Errorf("commands.backup.args must not set workflow-owned streaming option: %s", value)
			}
		}
	}
	if len(backupProfile.Copies) != 0 {
		if _, configured := backupProfile.Commands["copy"]; configured {
			return errors.New("commands.copy cannot be combined with copies; use copies.<target>.args")
		}
	}
	if (backupProfile.PruneBefore || backupProfile.PruneAfter) && len(backupProfile.ForgetArgs) == 0 {
		return errors.New("backup pruning requires non-empty forget_args")
	}
	for _, hooks := range []struct {
		name   string
		values []Hook
	}{
		{"run_before", backupProfile.RunBefore},
		{"run_after", backupProfile.RunAfter},
		{"run_after_fail", backupProfile.RunAfterFail},
		{"run_finally", backupProfile.RunFinally},
	} {
		if err := validateHooks(hooks.name, hooks.values); err != nil {
			return err
		}
	}
	return nil
}

func normalizeProfileSchedules(backupProfile *Profile) error {
	if backupProfile.Schedule != nil {
		schedule := backupProfile.Schedule
		if schedule.Backend == "" {
			schedule.Backend = "auto"
		}
		if !validScheduleBackend(schedule.Backend) {
			return fmt.Errorf("schedule.backend is unsupported: %s", schedule.Backend)
		}
		normalized, err := cronexpr.Normalize(schedule.Cron)
		if err != nil {
			return fmt.Errorf("invalid schedule.cron: %w", err)
		}
		schedule.Cron = normalized
	}
	if backupProfile.Forget != nil {
		forget := backupProfile.Forget
		if len(backupProfile.ForgetArgs) == 0 {
			return errors.New("forget schedule requires non-empty forget_args")
		}
		if forget.Backend == "" {
			forget.Backend = "auto"
		}
		if !validScheduleBackend(forget.Backend) {
			return fmt.Errorf("forget.backend is unsupported: %s", forget.Backend)
		}
		if forget.Cron != "" && forget.Schedule != "" {
			return errors.New("forget must not set both cron and deprecated schedule")
		}
		expression := forget.Cron
		if expression == "" {
			expression = forget.Schedule
		}
		normalized, err := cronexpr.Normalize(expression)
		if err != nil {
			return fmt.Errorf("invalid forget.cron: %w", err)
		}
		forget.Cron = normalized
		forget.Schedule = ""
	}
	return nil
}

func validScheduleBackend(value string) bool {
	return value == "auto" || value == "cron" || value == "launchd" || value == "systemd" || value == "windows"
}

// profileConfig keeps optional values distinct from their runtime defaults.
type profileConfig struct {
	Parent               string                   `json:"parent,omitempty"`
	Repository           *string                  `json:"repository"`
	PrivateFile          *string                  `json:"private_file,omitempty"`
	Credentials          *RepositoryCredentials   `json:"credentials,omitempty"`
	BackupPaths          []string                 `json:"backup_paths"`
	Stream               *Stream                  `json:"stream,omitempty"`
	InitializeRepository *bool                    `json:"initialize_repository,omitempty"`
	SQLiteDatabases      []SQLiteDatabase         `json:"sqlite_databases"`
	PostgreSQLDatabases  []PostgreSQLDatabase     `json:"postgresql_databases,omitempty"`
	MongoDBDatabases     []MongoDBDatabase        `json:"mongodb_databases,omitempty"`
	MySQLDatabases       []MySQLDatabase          `json:"mysql_databases,omitempty"`
	SQLServerDatabases   []SQLServerDatabase      `json:"sqlserver_databases,omitempty"`
	DatabaseConcurrency  *int                     `json:"database_concurrency,omitempty"`
	Databases            *databaseConfig          `json:"databases,omitempty"`
	ResticArgs           []string                 `json:"restic_args"`
	Commands             map[string]ResticCommand `json:"commands,omitempty"`
	BackupArgs           []string                 `json:"backup_args"`
	Tags                 []string                 `json:"tags"`
	ForgetArgs           []string                 `json:"forget_args"`
	CheckArgs            []string                 `json:"check_args"`
	CheckBefore          *bool                    `json:"check_before"`
	CheckAfter           *bool                    `json:"check_after"`
	PruneBefore          *bool                    `json:"prune_before"`
	PruneAfter           *bool                    `json:"prune_after"`
	RunBefore            []Hook                   `json:"run_before"`
	RunAfter             []Hook                   `json:"run_after"`
	RunAfterFail         []Hook                   `json:"run_after_fail"`
	RunFinally           []Hook                   `json:"run_finally"`
	Schedule             *Schedule                `json:"schedule,omitempty"`
	Forget               *ForgetSchedule          `json:"forget,omitempty"`
	Copies               map[string]*CopyTarget   `json:"copies,omitempty"`
	Monitoring           *Monitoring              `json:"monitoring,omitempty"`
	Runtime              *Runtime                 `json:"runtime,omitempty"`
}

func validateStream(value Profile) error {
	if value.Stream == nil {
		return nil
	}
	if value.Stream.Filename == "" || strings.ContainsRune(value.Stream.Filename, 0) {
		return errors.New("stream.filename must be a non-empty string without NUL bytes")
	}
	filename := value.Stream.Filename
	if strings.Contains(filename, `\`) || path.IsAbs(filename) || path.Clean(filename) != filename || filename == "." {
		return errors.New("stream.filename must be a clean relative logical filename using forward slashes")
	}
	for _, argument := range value.Stream.Command {
		if argument == "" || strings.ContainsRune(argument, 0) {
			return errors.New("stream.command must not contain empty arguments or NUL bytes")
		}
	}
	if len(value.BackupPaths) != 0 || value.DatabaseCount() != 0 {
		return errors.New("stream must not be combined with backup_paths or databases")
	}
	if value.Schedule != nil {
		return ValidateScheduledBackup(value)
	}
	return nil
}

func resolve(configDir, name string, chain []string) (profileConfig, error) {
	document, err := resolveDocument(configDir, name, chain)
	if err != nil {
		return profileConfig{}, err
	}
	data, err := json.Marshal(document)
	if err != nil {
		return profileConfig{}, fmt.Errorf("merge profile %s: %w", name, err)
	}
	configured := profileConfig{Monitoring: &Monitoring{
		BackupStatistics:   true,
		StatusFile:         "latest.json",
		PrometheusTextfile: "metrics.prom",
	}}
	if err := decodeStrictJSON(data, &configured); err != nil {
		return profileConfig{}, fmt.Errorf("merge profile %s: %w", name, err)
	}
	// The default log is applied after decoding because encoding/json decodes
	// into existing slice elements, which would leak its path into user entries.
	var declared struct {
		Monitoring *struct {
			Logs json.RawMessage `json:"logs"`
		} `json:"monitoring"`
	}
	if err := json.Unmarshal(data, &declared); err != nil {
		return profileConfig{}, fmt.Errorf("merge profile %s: %w", name, err)
	}
	if configured.Monitoring != nil && (declared.Monitoring == nil || declared.Monitoring.Logs == nil) {
		configured.Monitoring.Logs = []LogDestination{{Type: "file", Path: "events.jsonl"}}
	}
	if err := configured.normalizeDatabases(); err != nil {
		return profileConfig{}, fmt.Errorf("invalid profile %s: %w", name, err)
	}
	return configured, nil
}

func resolveDocument(configDir, name string, chain []string) (map[string]json.RawMessage, error) {
	if err := ValidateName(name); err != nil {
		return nil, fmt.Errorf("invalid parent profile %q: %w", name, err)
	}
	for _, ancestor := range chain {
		if strings.EqualFold(ancestor, name) {
			return nil, fmt.Errorf("profile inheritance cycle: %s", strings.Join(append(chain, name), " -> "))
		}
	}
	path := filepath.Join(configDir, name+".json")
	data, info, err := readStrictJSONFile(path, "profile")
	if err != nil {
		if len(chain) > 0 {
			return nil, fmt.Errorf("cannot load parent profile %q: %w", name, err)
		}
		return nil, err
	}
	var child profileConfig
	if err := decodeStrictJSON(data, &child); err != nil {
		return nil, fmt.Errorf("cannot load profile %s: %w", path, err)
	}
	validated := child
	if err := validated.normalizeDatabases(); err != nil {
		return nil, fmt.Errorf("invalid profile %s: %w", name, err)
	}
	if validated.containsInlineSecrets() {
		if err := ensureFileSecurity(info, path, "profile containing secrets"); err != nil {
			return nil, err
		}
	}
	if err := validateConfiguredDatabases(validated.SQLiteDatabases); err != nil {
		return nil, fmt.Errorf("invalid profile %s: %w", name, err)
	}
	if err := validateConfiguredNames(validated.PostgreSQLDatabases, func(v PostgreSQLDatabase) string { return v.Name }); err != nil {
		return nil, fmt.Errorf("invalid profile %s PostgreSQL databases: %w", name, err)
	}
	if err := validateConfiguredNames(validated.MongoDBDatabases, func(v MongoDBDatabase) string { return v.Name }); err != nil {
		return nil, fmt.Errorf("invalid profile %s MongoDB databases: %w", name, err)
	}
	if err := validateConfiguredNames(validated.MySQLDatabases, func(v MySQLDatabase) string { return v.Name }); err != nil {
		return nil, fmt.Errorf("invalid profile %s MySQL databases: %w", name, err)
	}
	if err := validateConfiguredNames(validated.SQLServerDatabases, func(v SQLServerDatabase) string { return v.Name }); err != nil {
		return nil, fmt.Errorf("invalid profile %s SQL Server databases: %w", name, err)
	}
	var childDocument map[string]json.RawMessage
	if err := decodeStrictJSON(data, &childDocument); err != nil {
		return nil, fmt.Errorf("cannot load profile %s: %w", path, err)
	}
	if child.Parent == "" {
		return childDocument, nil
	}
	parent, err := resolveDocument(configDir, child.Parent, append(chain, name))
	if err != nil {
		return nil, err
	}
	// Credentials and private-file selection always belong to the requested
	// profile and must never flow down from a parent.
	deleteJSONField(parent, "credentials")
	deleteJSONField(parent, "private_file")
	deleteInheritedCopyCredentials(parent)
	merged, err := mergeJSONObjects(parent, childDocument)
	if err != nil {
		return nil, fmt.Errorf("merge profile %s: %w", name, err)
	}
	return merged, nil
}

func deleteInheritedCopyCredentials(document map[string]json.RawMessage) {
	key := matchingJSONKey(document, "copies")
	var copies map[string]json.RawMessage
	if json.Unmarshal(document[key], &copies) != nil {
		return
	}
	for name, rawTarget := range copies {
		var target map[string]json.RawMessage
		if json.Unmarshal(rawTarget, &target) != nil {
			continue
		}
		deleteJSONField(target, "private_file")
		deleteJSONField(target, "credentials")
		encoded, err := json.Marshal(target)
		if err != nil {
			return
		}
		copies[name] = encoded
	}
	encoded, err := json.Marshal(copies)
	if err == nil {
		document[key] = encoded
	}
}

func mergeJSONObjects(parent, child map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	return mergeJSONObjectsAtPath(parent, child, nil)
}

func mergeJSONObjectsAtPath(parent, child map[string]json.RawMessage, path []string) (map[string]json.RawMessage, error) {
	if len(path) > 100 {
		return nil, errors.New("profile objects are nested too deeply")
	}
	result := make(map[string]json.RawMessage, len(parent)+len(child))
	for key, value := range parent {
		result[key] = append(json.RawMessage(nil), value...)
	}
	for key, childValue := range child {
		parentKey := matchingJSONKey(result, key)
		if passwordObjectIsAtomic(path, key) {
			delete(result, parentKey)
			result[key] = append(json.RawMessage(nil), childValue...)
			continue
		}
		var childObject map[string]json.RawMessage
		var parentObject map[string]json.RawMessage
		if json.Unmarshal(childValue, &childObject) == nil && childObject != nil &&
			json.Unmarshal(result[parentKey], &parentObject) == nil && parentObject != nil {
			mergedObject, err := mergeJSONObjectsAtPath(parentObject, childObject, append(path, key))
			if err != nil {
				return nil, err
			}
			merged, err := json.Marshal(mergedObject)
			if err != nil {
				return nil, err
			}
			delete(result, parentKey)
			result[key] = merged
			continue
		}
		delete(result, parentKey)
		result[key] = append(json.RawMessage(nil), childValue...)
	}
	return result, nil
}

func deleteJSONField(object map[string]json.RawMessage, name string) {
	delete(object, matchingJSONKey(object, name))
}

func matchingJSONKey(object map[string]json.RawMessage, name string) string {
	for key := range object {
		if strings.EqualFold(key, name) {
			return key
		}
	}
	return name
}

func (configured profileConfig) containsInlineSecrets() bool {
	if configured.Repository != nil && redactRepository(*configured.Repository) != *configured.Repository {
		return true
	}
	if configured.Credentials != nil && (configured.Credentials.Environment != nil || configured.Credentials.Password.Configured()) {
		return true
	}
	if configured.Monitoring != nil && monitoringContainsSecrets(*configured.Monitoring) {
		return true
	}
	for _, target := range configured.Copies {
		if target != nil && (redactRepository(target.Repository) != target.Repository || target.Credentials.Environment != nil || target.Credentials.Password.Configured()) {
			return true
		}
	}
	for _, database := range configured.profile("").DatabaseBackups() {
		if connectionHasPassword(database.ConnectionConfig()) {
			return true
		}
	}
	return false
}

func monitoringContainsSecrets(monitoring Monitoring) bool {
	if monitoring.Pushgateway != nil &&
		(endpointContainsSecrets(monitoring.Pushgateway.URL) || len(monitoring.Pushgateway.Headers) > 0) {
		return true
	}
	for _, hook := range monitoring.HTTP {
		if endpointContainsSecrets(hook.URL) || len(hook.Headers) > 0 || hook.Body != "" || hook.BodyTemplate != "" {
			return true
		}
	}
	return false
}

func endpointContainsSecrets(endpoint string) bool {
	return endpoint != "" && redactEndpoint(endpoint) != endpoint
}

func connectionHasPassword(connection *DatabaseConnection) bool {
	return connection != nil && connection.Password != nil && connection.Password.Configured()
}

// ValidateScheduledBackup ensures unattended backups have an input producer.
func ValidateScheduledBackup(value Profile) error {
	if value.Stream != nil && len(value.Stream.Command) == 0 {
		return errors.New("stdin stream backups cannot be scheduled; configure stream.command")
	}
	return nil
}
