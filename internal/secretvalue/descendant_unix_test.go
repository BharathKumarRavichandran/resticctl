//go:build !windows

package secretvalue

import (
	"context"
	"testing"
	"time"
)

func TestRunCommandReturnsWhenDescendantKeepsStdoutOpen(t *testing.T) {
	done := make(chan error, 1)
	go func() {
		value, err := RunCommand(context.Background(), []string{"/bin/sh", "-c", "printf secret; sleep 20 &"})
		if err == nil && string(value) != "secret" {
			t.Errorf("value = %q", value)
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunCommand error = %v", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("RunCommand blocked on a background descendant holding stdout")
	}
}
