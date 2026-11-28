//go:build linux

package hostpolicy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOnACPowerCountsOnlyExternalSupplies(t *testing.T) {
	root := t.TempDir()
	write := func(supply, name, value string) {
		directory := filepath.Join(root, supply)
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, name), []byte(value+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("AC", "type", "Mains")
	write("AC", "online", "0")
	write("hidpp_battery_0", "type", "Battery")
	write("hidpp_battery_0", "scope", "Device")
	write("hidpp_battery_0", "online", "1")
	original := filepathGlob
	filepathGlob = func(string) ([]string, error) { return filepath.Glob(filepath.Join(root, "*", "online")) }
	defer func() { filepathGlob = original }()
	if onAC, err := (systemProbe{}).OnACPower(); err != nil || onAC {
		t.Fatalf("OnACPower = %t, %v with mains offline and a peripheral online", onAC, err)
	}
	write("AC", "online", "1")
	if onAC, err := (systemProbe{}).OnACPower(); err != nil || !onAC {
		t.Fatalf("OnACPower = %t, %v with mains online", onAC, err)
	}
}
