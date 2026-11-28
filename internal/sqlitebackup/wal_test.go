package sqlitebackup

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestSnapshotOfWALDatabaseLeavesNoSidecarFiles(t *testing.T) {
	sourceDirectory := t.TempDir()
	sourcePath := filepath.Join(sourceDirectory, "source.sqlite3")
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
	snapshotDirectory := t.TempDir()
	destination := filepath.Join(snapshotDirectory, "snapshot.sqlite3")
	if err := Create(context.Background(), sourcePath, destination); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(snapshotDirectory)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if len(names) != 1 || names[0] != "snapshot.sqlite3" {
		t.Fatalf("snapshot directory contains %q, want only snapshot.sqlite3", names)
	}
}
