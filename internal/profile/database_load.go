package profile

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

func (configured *profileConfig) normalizeDatabases() error {
	if configured.Databases == nil {
		return nil
	}
	if configured.SQLiteDatabases != nil || configured.PostgreSQLDatabases != nil || configured.MongoDBDatabases != nil ||
		configured.MySQLDatabases != nil || configured.SQLServerDatabases != nil || configured.DatabaseConcurrency != nil {
		return errors.New("databases must not be combined with legacy top-level database fields")
	}
	configured.DatabaseConcurrency = configured.Databases.Concurrency
	var err error
	if configured.SQLiteDatabases, err = namedDatabaseValues(configured.Databases.SQLite, func(value SQLiteDatabase) string { return value.Name }, func(value *SQLiteDatabase, name string) { value.Name = name }); err != nil {
		return fmt.Errorf("invalid databases.sqlite: %w", err)
	}
	if configured.PostgreSQLDatabases, err = namedDatabaseValues(configured.Databases.PostgreSQL, func(value PostgreSQLDatabase) string { return value.Name }, func(value *PostgreSQLDatabase, name string) { value.Name = name }); err != nil {
		return fmt.Errorf("invalid databases.postgresql: %w", err)
	}
	if configured.MongoDBDatabases, err = namedDatabaseValues(configured.Databases.MongoDB, func(value MongoDBDatabase) string { return value.Name }, func(value *MongoDBDatabase, name string) { value.Name = name }); err != nil {
		return fmt.Errorf("invalid databases.mongodb: %w", err)
	}
	if configured.MySQLDatabases, err = namedDatabaseValues(configured.Databases.MySQL, func(value MySQLDatabase) string { return value.Name }, func(value *MySQLDatabase, name string) { value.Name = name }); err != nil {
		return fmt.Errorf("invalid databases.mysql: %w", err)
	}
	if configured.SQLServerDatabases, err = namedDatabaseValues(configured.Databases.SQLServer, func(value SQLServerDatabase) string { return value.Name }, func(value *SQLServerDatabase, name string) { value.Name = name }); err != nil {
		return fmt.Errorf("invalid databases.sqlserver: %w", err)
	}
	configured.Databases = nil
	return nil
}

func namedDatabaseValues[T any](values map[string]T, configuredName func(T) string, setName func(*T, string)) ([]T, error) {
	if values == nil {
		return nil, nil
	}
	names := make([]string, 0, len(values))
	for name := range values {
		if !isPortableName(name) {
			return nil, fmt.Errorf("invalid backup name %q", name)
		}
		names = append(names, name)
	}
	sort.Strings(names)
	result := make([]T, 0, len(names))
	for _, name := range names {
		value := values[name]
		if configuredName(value) != "" {
			return nil, fmt.Errorf("database %q must not contain a name field", name)
		}
		setName(&value, name)
		result = append(result, value)
	}
	return result, nil
}

func validateConfiguredNames[T any](values []T, name func(T) string) error {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		key := strings.ToLower(name(value))
		if _, ok := seen[key]; ok {
			return fmt.Errorf("duplicate backup name: %s", name(value))
		}
		seen[key] = struct{}{}
	}
	return nil
}

func validateConfiguredDatabases(databases []SQLiteDatabase) error {
	names := make(map[string]struct{}, len(databases))
	for _, database := range databases {
		normalized := strings.ToLower(database.Name)
		if _, exists := names[normalized]; exists {
			return fmt.Errorf("duplicate SQLite backup name: %s", database.Name)
		}
		names[normalized] = struct{}{}
	}
	return nil
}

func validateExternalDatabases(p *Profile, base string) error {
	seen := make(map[string]struct{})
	checkName := func(backend, name string) error {
		if !isPortableName(name) {
			return fmt.Errorf("invalid %s backup name: %s", backend, name)
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			return fmt.Errorf("duplicate database backup name: %s", name)
		}
		seen[key] = struct{}{}
		return nil
	}
	for _, db := range p.SQLiteDatabases {
		seen[strings.ToLower(db.Name)] = struct{}{}
	}
	for i := range p.PostgreSQLDatabases {
		db := &p.PostgreSQLDatabases[i]
		if err := checkName("PostgreSQL", db.Name); err != nil {
			return err
		}
		if db.Database == "" {
			return fmt.Errorf("PostgreSQL database is missing: %s", db.Name)
		}
		if strings.Contains(db.Database, "://") || strings.Contains(strings.ToLower(db.Database), "password=") {
			return fmt.Errorf("PostgreSQL database for %s must be a name, not a credential-bearing connection string", db.Name)
		}
		if strings.HasPrefix(db.Database, "-") {
			return fmt.Errorf("PostgreSQL database for %s must not start with a hyphen", db.Name)
		}
		if db.Port < 0 || db.Port > 65535 {
			return fmt.Errorf("invalid PostgreSQL port for %s", db.Name)
		}
		if db.Executable == "" {
			db.Executable = "pg_dump"
		}
		if db.GlobalsExecutable == "" {
			db.GlobalsExecutable = "pg_dumpall"
		}
		if hasNUL(db.Database, db.Host, db.Username, db.Executable, db.GlobalsExecutable) {
			return fmt.Errorf("PostgreSQL configuration for %s must not contain NUL bytes", db.Name)
		}
		if err := validateNames("PostgreSQL table pattern", db.Name, db.TablePatterns); err != nil {
			return err
		}
		if len(db.TablePatterns) > 0 && containsAnyOption(db.Args,
			"--exclude-table", "--exclude-table-and-children", "--exclude-table-data", "--exclude-table-data-and-children",
			"--schema", "-n", "--exclude-schema", "-N", "--table-and-children") {
			return fmt.Errorf("PostgreSQL table_patterns for %s cannot be combined with other selection options", db.Name)
		}
		if err := validateDatabaseArgs("PostgreSQL", db.Args, "--file", "-f", "--password", "--dbname", "-d", "--host", "-h", "--port", "-p", "--username", "-U", "--table", "-t"); err != nil {
			return err
		}
	}
	for i := range p.MongoDBDatabases {
		db := &p.MongoDBDatabases[i]
		if err := checkName("MongoDB", db.Name); err != nil {
			return err
		}
		if db.Port < 0 || db.Port > 65535 {
			return fmt.Errorf("invalid MongoDB port for %s", db.Name)
		}
		if db.Executable == "" {
			db.Executable = "mongodump"
		}
		if hasNUL(db.Database, db.Host, db.Username, db.Executable, db.ConfigFile) {
			return fmt.Errorf("MongoDB configuration for %s must not contain NUL bytes", db.Name)
		}
		if db.Collection != "" && db.Database == "" {
			return fmt.Errorf("MongoDB collection requires a database: %s", db.Name)
		}
		if len(db.ExcludeCollections) > 0 && db.Database == "" {
			return fmt.Errorf("MongoDB exclude_collections require a database: %s", db.Name)
		}
		if db.Collection != "" && len(db.ExcludeCollections) > 0 {
			return fmt.Errorf("MongoDB database %s must not set both collection and exclude_collections", db.Name)
		}
		if strings.ContainsRune(db.Collection, 0) {
			return fmt.Errorf("invalid MongoDB collection for %s", db.Name)
		}
		if err := validateNames("MongoDB excluded collection", db.Name, db.ExcludeCollections); err != nil {
			return err
		}
		if (db.Collection != "" || len(db.ExcludeCollections) > 0) && containsAnyOption(db.Args, "--oplog", "--excludeCollectionsWithPrefix", "--query", "-q", "--queryFile") {
			return fmt.Errorf("MongoDB selection for %s cannot be combined with other selection options", db.Name)
		}
		if err := validateDatabaseArgs("MongoDB", db.Args, "--out", "-o", "--archive", "--password", "-p", "--uri", "--config", "--host", "-h", "--port", "--db", "-d", "--username", "-u", "--collection", "-c", "--excludeCollection"); err != nil {
			return err
		}
		if db.ConfigFile != "" {
			path, err := expandPath(db.ConfigFile, base)
			if err != nil {
				return fmt.Errorf("invalid MongoDB config_file: %w", err)
			}
			if err := ensurePrivateFile(path, "MongoDB config"); err != nil {
				return err
			}
			db.ConfigFile = path
		}
	}
	for i := range p.MySQLDatabases {
		db := &p.MySQLDatabases[i]
		if err := checkName("MySQL", db.Name); err != nil {
			return err
		}
		if db.Database == "" {
			return fmt.Errorf("MySQL database is missing: %s", db.Name)
		}
		if db.Port < 0 || db.Port > 65535 {
			return fmt.Errorf("invalid MySQL port for %s", db.Name)
		}
		if db.Host != "" && db.Socket != "" {
			return fmt.Errorf("MySQL database %s must not set both host and socket", db.Name)
		}
		if db.Executable == "" {
			db.Executable = "mysqldump"
		}
		if hasNUL(db.Database, db.Host, db.Socket, db.Username, db.Executable) {
			return fmt.Errorf("MySQL configuration for %s must not contain NUL bytes", db.Name)
		}
		if strings.HasPrefix(db.Database, "-") {
			return fmt.Errorf("MySQL database for %s must not start with a hyphen", db.Name)
		}
		for _, table := range db.Tables {
			if table == "" || strings.HasPrefix(table, "-") || strings.ContainsRune(table, 0) {
				return fmt.Errorf("invalid MySQL table for %s: %q", db.Name, table)
			}
		}
		if err := validateDatabaseArgs("MySQL", db.Args,
			"--defaults-file", "--defaults-extra-file", "--login-path", "--password", "-p",
			"--result-file", "-r", "--host", "-h", "--port", "-P", "--socket", "-S",
			"--user", "-u", "--databases", "--all-databases", "--tables", "--single-transaction",
			"--routines", "-R", "--events", "-E", "--triggers", "--skip-triggers"); err != nil {
			return err
		}
	}
	for i := range p.SQLServerDatabases {
		db := &p.SQLServerDatabases[i]
		if err := checkName("SQL Server", db.Name); err != nil {
			return err
		}
		if db.Database == "" {
			return fmt.Errorf("SQL Server database is missing: %s", db.Name)
		}
		if db.BackupDirectory == "" {
			return fmt.Errorf("SQL Server backup_directory is missing: %s", db.Name)
		}
		if db.Port < 0 || db.Port > 65535 {
			return fmt.Errorf("invalid SQL Server port for %s", db.Name)
		}
		if db.Port != 0 && db.Host == "" {
			return fmt.Errorf("SQL Server port for %s requires a host", db.Name)
		}
		if db.Executable == "" {
			db.Executable = "sqlcmd"
		}
		if hasNUL(db.Database, db.BackupDirectory, db.Host, db.Username, db.Executable) {
			return fmt.Errorf("SQL Server configuration for %s must not contain NUL bytes", db.Name)
		}
		backupDirectory, err := expandPath(db.BackupDirectory, base)
		if err != nil {
			return fmt.Errorf("invalid SQL Server backup_directory for %s: %w", db.Name, err)
		}
		db.BackupDirectory = backupDirectory
		if err := validateDatabaseArgs("SQL Server", db.Args, "-Q", "-q", "-i", "-o", "-P", "-S", "-U", "-d", "-M"); err != nil {
			return err
		}
	}
	return nil
}

func validateNames(kind, database string, values []string) error {
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		if value == "" || strings.ContainsRune(value, 0) {
			return fmt.Errorf("invalid %s for %s: %q", kind, database, value)
		}
		if _, exists := seen[value]; exists {
			return fmt.Errorf("duplicate %s for %s: %q", kind, database, value)
		}
		seen[value] = struct{}{}
	}
	return nil
}

func containsAnyOption(args []string, options ...string) bool {
	for _, arg := range args {
		for _, option := range options {
			if arg == option || strings.HasPrefix(arg, option+"=") || (len(option) == 2 && strings.HasPrefix(arg, option) && len(arg) > 2) {
				return true
			}
		}
	}
	return false
}

func hasNUL(values ...string) bool {
	for _, value := range values {
		if strings.ContainsRune(value, 0) {
			return true
		}
	}
	return false
}

func validateDatabaseArgs(backend string, args []string, forbidden ...string) error {
	for _, arg := range args {
		if arg == "" || strings.ContainsRune(arg, 0) {
			return fmt.Errorf("%s args must not contain empty strings or NUL bytes", backend)
		}
		for _, option := range forbidden {
			if arg == option || strings.HasPrefix(arg, option+"=") || (len(option) == 2 && strings.HasPrefix(arg, option) && len(arg) > 2) {
				return fmt.Errorf("%s args must not contain unsafe option %s", backend, option)
			}
		}
	}
	return nil
}

func validateDatabaseArtifacts(value Profile) error {
	paths := make(map[string]string)
	for _, db := range value.DatabaseBackups() {
		for _, path := range db.ArtifactNames().All() {
			key := strings.ToLower(path)
			if owner, exists := paths[key]; exists {
				return fmt.Errorf("database backups %s and %s produce conflicting artifact %s", owner, db.BackupName(), path)
			}
			paths[key] = db.BackupName()
		}
	}
	return nil
}
