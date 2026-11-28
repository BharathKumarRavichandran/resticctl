package restic

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRecoverRepositoryLocksDoesNotTruncateLongLockListing(t *testing.T) {
	previous := isProcessActive
	t.Cleanup(func() { isProcessActive = previous })
	isProcessActive = func(int) (bool, error) { return false, nil }
	now := time.Now().UTC()
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	stale, _ := json.Marshal(repositoryLock{Time: now.Add(-2 * time.Hour), PID: 1002, Hostname: host})
	encodedLocks, _ := json.Marshal(map[string]string{"abc123": string(stale)})
	listing := strings.Repeat("\n", 70<<10) + "abc123"
	logPath := filepath.Join(t.TempDir(), "restic.json")
	client := &Client{executable: os.Args[0], prefixArguments: []string{"-test.run=TestResticHelper", "--"}, stdout: io.Discard, stderr: io.Discard}
	config := Config{Repository: "local:repository", PasswordValue: "secret", Environment: map[string]string{
		"GO_WANT_RESTIC_HELPER": "1", "RESTIC_HELPER_LOCKS": "1", "RESTIC_HELPER_LOCK_IDS": listing,
		"RESTIC_HELPER_LOCK_JSONS": string(encodedLocks), "RESTIC_HELPER_LOG": logPath,
	}}
	if err := client.RecoverRepositoryLocks(context.Background(), config, time.Hour, false, now); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(logPath)
	var result helperResult
	_ = json.Unmarshal(data, &result)
	if !strings.Contains(strings.Join(result.Arguments, " "), "unlock") {
		t.Fatalf("stale lock beyond 64 KiB of listing was not unlocked; last command = %v", result.Arguments)
	}
}
