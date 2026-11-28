//go:build !windows

package main

import (
	"os"
	"os/signal"
	"syscall"
)

func handledSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGHUP, syscall.SIGTERM}
}

// ignoreBrokenPipe turns a broken stdout or stderr into an EPIPE write error
// so deferred cleanup still runs. Unlike signal.Ignore, children keep the
// default disposition.
func ignoreBrokenPipe() {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
}

func exitCodeForSignal(signal os.Signal) int {
	if value, ok := signal.(syscall.Signal); ok {
		return 128 + int(value)
	}
	return 1
}
