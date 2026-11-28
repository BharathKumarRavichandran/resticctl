package profile

import (
	"path/filepath"
	"testing"
)

func TestLoadRejectsUnicodeFoldedDuplicateKey(t *testing.T) {
	directory := t.TempDir()
	writePrivate(t, filepath.Join(directory, "example.json"),
		`{"repository":"local:/reviewed","repo\u017fitory":"local:/attacker","credentials":{"password":{"value":"secret"}}}`)
	loaded, err := Load(directory, "example")
	if err == nil {
		t.Fatalf("duplicate repository key accepted; effective repository = %q", loaded.Repository)
	}
}

func TestNamesCannotAliasPrivateOverlay(t *testing.T) {
	directory := t.TempDir()
	writePrivate(t, filepath.Join(directory, "home.json"), `{"repository":"local:/repo","private_file":"home.private.json"}`)
	writePrivate(t, filepath.Join(directory, "home.private.json"), `{"repository":"local:/repo","credentials":{"password":{"value":"secret"}}}`)
	if _, err := Load(directory, "home"); err != nil {
		t.Fatal(err)
	}
	listed, _ := List(directory)
	aliased, err := Load(directory, "home.private")
	if err == nil {
		t.Fatalf("Load(home.private) loaded home's private overlay as a profile (repository %q); List = %v", aliased.Repository, listed)
	}
}
