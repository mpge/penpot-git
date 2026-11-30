package gitsync

import "os"

// interrupt stops a process. Windows has no signal to ask first.
func interrupt(p *os.Process) error { return p.Kill() }
