package databasebackup

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"resticctl/internal/profile"
)

func TestSQLiteStageLeavesOnlyPublishedArtifact(t *testing.T) {
	sourcePath := filepath.Join(t.TempDir(), "app.sqlite3")
	source, err := sql.Open("sqlite", sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	for _, statement := range []string{"PRAGMA journal_mode=WAL", "CREATE TABLE items (value TEXT)", "INSERT INTO items VALUES ('x')"} {
		if _, err := source.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	staging := t.TempDir()
	provider := SQLite{Database: profile.SQLiteDatabase{Name: "app", Path: sourcePath}}
	if err := provider.Stage(context.Background(), nil, staging, nil); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(staging, "databases"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if len(names) != 1 || names[0] != "app.sqlite3" {
		t.Fatalf("staged databases directory = %q, want only app.sqlite3", names)
	}
}
