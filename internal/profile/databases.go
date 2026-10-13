package profile

type SQLiteDatabase struct {
	Name string `json:"name,omitempty"`
	Path string `json:"path"`
}

type DatabaseConnection struct {
	Database string          `json:"database,omitempty"`
	Hosts    []string        `json:"hosts,omitempty"`
	Socket   string          `json:"socket,omitempty"`
	Username string          `json:"username,omitempty"`
	Password *PasswordSource `json:"password,omitempty"`
}

type MongoDBOptions struct {
	ReplicaSet string `json:"replica_set,omitempty"`
	ConfigFile string `json:"config_file,omitempty"`
}

type PostgreSQLOptions struct {
	RequirePrimary bool `json:"require_primary,omitempty"`
}

type PostgreSQLDatabase struct {
	Connection        *DatabaseConnection `json:"connection,omitempty"`
	Options           *PostgreSQLOptions  `json:"options,omitempty"`
	Name              string              `json:"name,omitempty"`
	Database          string              `json:"database,omitempty"`
	Host              string              `json:"host,omitempty"`
	Hosts             []string            `json:"-"`
	Port              int                 `json:"port,omitempty"`
	Username          string              `json:"username,omitempty"`
	Executable        string              `json:"executable,omitempty"`
	Args              []string            `json:"args,omitempty"`
	TablePatterns     []string            `json:"table_patterns,omitempty"`
	Globals           bool                `json:"globals,omitempty"`
	GlobalsExecutable string              `json:"globals_executable,omitempty"`
}

type MongoDBDatabase struct {
	Connection         *DatabaseConnection `json:"connection,omitempty"`
	Options            *MongoDBOptions     `json:"options,omitempty"`
	Name               string              `json:"name,omitempty"`
	Database           string              `json:"database,omitempty"`
	Host               string              `json:"host,omitempty"`
	Hosts              []string            `json:"-"`
	Port               int                 `json:"port,omitempty"`
	Username           string              `json:"username,omitempty"`
	Executable         string              `json:"executable,omitempty"`
	ConfigFile         string              `json:"config_file,omitempty"`
	Args               []string            `json:"args,omitempty"`
	Collection         string              `json:"collection,omitempty"`
	ExcludeCollections []string            `json:"exclude_collections,omitempty"`
}

type MySQLDatabase struct {
	Connection *DatabaseConnection `json:"connection,omitempty"`
	Name       string              `json:"name,omitempty"`
	Database   string              `json:"database,omitempty"`
	Host       string              `json:"host,omitempty"`
	Port       int                 `json:"port,omitempty"`
	Socket     string              `json:"socket,omitempty"`
	Username   string              `json:"username,omitempty"`
	Executable string              `json:"executable,omitempty"`
	Args       []string            `json:"args,omitempty"`
	Tables     []string            `json:"tables,omitempty"`
	Routines   bool                `json:"routines,omitempty"`
	Events     bool                `json:"events,omitempty"`
	Triggers   bool                `json:"triggers,omitempty"`
}

type SQLServerDatabase struct {
	Connection      *DatabaseConnection `json:"connection,omitempty"`
	Name            string              `json:"name,omitempty"`
	Database        string              `json:"database,omitempty"`
	BackupDirectory string              `json:"backup_directory"`
	Host            string              `json:"host,omitempty"`
	Port            int                 `json:"port,omitempty"`
	Username        string              `json:"username,omitempty"`
	Executable      string              `json:"executable,omitempty"`
	Args            []string            `json:"args,omitempty"`
	Compress        bool                `json:"compress,omitempty"`
}

type databaseConfig struct {
	Concurrency *int                          `json:"concurrency,omitempty"`
	SQLite      map[string]SQLiteDatabase     `json:"sqlite,omitempty"`
	PostgreSQL  map[string]PostgreSQLDatabase `json:"postgresql,omitempty"`
	MongoDB     map[string]MongoDBDatabase    `json:"mongodb,omitempty"`
	MySQL       map[string]MySQLDatabase      `json:"mysql,omitempty"`
	SQLServer   map[string]SQLServerDatabase  `json:"sqlserver,omitempty"`
}

// DatabaseBackup exposes the shared properties of strongly typed database sources.
type DatabaseBackup interface {
	BackupName() string
	ProviderName() string
	ArtifactNames() DatabaseArtifacts
	ConnectionConfig() *DatabaseConnection
}

type DatabaseArtifacts struct {
	Primary   string
	Globals   string
	Selection string
}

func (artifacts DatabaseArtifacts) All() []string {
	paths := []string{artifacts.Primary}
	if artifacts.Globals != "" {
		paths = append(paths, artifacts.Globals)
	}
	if artifacts.Selection != "" {
		paths = append(paths, artifacts.Selection)
	}
	return paths
}

// DatabaseBackups returns sources in their stable staging order.
func (value Profile) DatabaseBackups() []DatabaseBackup {
	var backups []DatabaseBackup
	for _, db := range value.SQLiteDatabases {
		backups = append(backups, db)
	}
	for _, db := range value.PostgreSQLDatabases {
		backups = append(backups, db)
	}
	for _, db := range value.MongoDBDatabases {
		backups = append(backups, db)
	}
	for _, db := range value.MySQLDatabases {
		backups = append(backups, db)
	}
	for _, db := range value.SQLServerDatabases {
		backups = append(backups, db)
	}
	return backups
}

func (value Profile) DatabaseCount() int {
	return len(value.DatabaseBackups())
}

func (db SQLiteDatabase) BackupName() string                 { return db.Name }
func (SQLiteDatabase) ProviderName() string                  { return "sqlite" }
func (SQLiteDatabase) ConnectionConfig() *DatabaseConnection { return nil }
func (db SQLiteDatabase) ArtifactNames() DatabaseArtifacts {
	return DatabaseArtifacts{Primary: db.Name + ".sqlite3"}
}

func (db PostgreSQLDatabase) BackupName() string                    { return db.Name }
func (PostgreSQLDatabase) ProviderName() string                     { return "postgresql" }
func (db PostgreSQLDatabase) ConnectionConfig() *DatabaseConnection { return db.Connection }
func (db PostgreSQLDatabase) ArtifactNames() DatabaseArtifacts {
	artifacts := DatabaseArtifacts{Primary: db.Name + ".dump"}
	if db.Globals {
		artifacts.Globals = db.Name + "-globals.sql"
	}
	if len(db.TablePatterns) > 0 {
		artifacts.Selection = selectionArtifact(db.Name)
	}
	return artifacts
}

func (db MongoDBDatabase) BackupName() string                    { return db.Name }
func (MongoDBDatabase) ProviderName() string                     { return "mongodb" }
func (db MongoDBDatabase) ConnectionConfig() *DatabaseConnection { return db.Connection }
func (db MongoDBDatabase) ArtifactNames() DatabaseArtifacts {
	artifacts := DatabaseArtifacts{Primary: db.Name}
	if db.Collection != "" || len(db.ExcludeCollections) > 0 {
		artifacts.Selection = selectionArtifact(db.Name)
	}
	return artifacts
}

func (db MySQLDatabase) BackupName() string                    { return db.Name }
func (MySQLDatabase) ProviderName() string                     { return "mysql" }
func (db MySQLDatabase) ConnectionConfig() *DatabaseConnection { return db.Connection }
func (db MySQLDatabase) ArtifactNames() DatabaseArtifacts {
	artifacts := DatabaseArtifacts{Primary: db.Name + ".sql"}
	if len(db.Tables) > 0 {
		artifacts.Selection = selectionArtifact(db.Name)
	}
	return artifacts
}

func (db SQLServerDatabase) BackupName() string                    { return db.Name }
func (SQLServerDatabase) ProviderName() string                     { return "sqlserver" }
func (db SQLServerDatabase) ConnectionConfig() *DatabaseConnection { return db.Connection }
func (db SQLServerDatabase) ArtifactNames() DatabaseArtifacts {
	return DatabaseArtifacts{Primary: db.Name + ".bak"}
}

func selectionArtifact(name string) string { return name + ".selection.json" }
