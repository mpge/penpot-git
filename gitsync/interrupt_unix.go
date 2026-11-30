//go:build !windows

package gitsync

import (
	"os"
	"syscall"
)

// interrupt asks a process to stop, so Git can remove its lock files.
func interrupt(p *os.Process) error { return p.Signal(syscall.SIGTERM) }
