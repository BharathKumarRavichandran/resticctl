package process

import (
	"context"
	"errors"
	"os/exec"
	"time"
)

type Priority struct {
	Portable string
	Nice     *int
	IO       *IOPriority
	Windows  string
}

type IOPriority struct {
	Class string
	Level int
}

type priorityKey struct{}

func WithPriority(ctx context.Context, priority Priority) context.Context {
	return context.WithValue(ctx, priorityKey{}, priority)
}

// Run starts command in an isolated process tree and terminates the whole tree
// when ctx is cancelled.
func Run(ctx context.Context, command *exec.Cmd) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := applyPriority(command, ctx.Value(priorityKey{})); err != nil {
		return err
	}
	if err := prepareTree(command); err != nil {
		return err
	}
	if command.WaitDelay == 0 {
		command.WaitDelay = pipeDrainDelay
	}
	if err := command.Start(); err != nil {
		return err
	}
	tree, err := superviseTree(command.Process)
	if err != nil {
		_ = command.Process.Kill()
		_ = command.Wait()
		return err
	}
	done := make(chan error, 1)
	go func() { done <- waitForExit(command) }()
	select {
	case err := <-done:
		return errors.Join(err, tree.close())
	case <-ctx.Done():
	}
	// Restic releases its repository lock when interrupted, so interrupt the
	// tree first and kill it only if it outlives the grace period.
	var stopErr error
	if interrupted, err := tree.interrupt(); err != nil || !interrupted {
		stopErr = errors.Join(err, tree.kill())
	} else {
		timer := time.NewTimer(interruptGrace)
		defer timer.Stop()
		select {
		case err := <-done:
			return errors.Join(ctx.Err(), withoutInterruptExit(err), tree.close())
		case <-timer.C:
			stopErr = tree.kill()
		}
	}
	<-done
	return errors.Join(ctx.Err(), stopErr, tree.close())
}

const (
	interruptGrace = 10 * time.Second
	// pipeDrainDelay bounds how long Wait drains pipe-backed output after the
	// child exits, so a background descendant holding the pipe cannot block.
	pipeDrainDelay = 2 * time.Second
)

func waitForExit(command *exec.Cmd) error {
	err := command.Wait()
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	return err
}

// The child's exit status after an interrupt only restates the cancellation.
func withoutInterruptExit(err error) error {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return nil
	}
	return err
}
