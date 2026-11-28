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
