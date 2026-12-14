package mcp

import (
	"io"
	"os"
	"os/exec"
)

// environ returns the ambient environment.
func environ() []string { return os.Environ() }

// drainStderr consumes server diagnostics so the pipe never blocks.
func drainStderr(name string, r io.Reader) {
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			// Diagnostics are intentionally discarded; enable for debugging.
			_ = name
			_ = buf[:n]
		}
		if err != nil {
			return
		}
	}
}

// setProcessGroup isolates the server process.
func setProcessGroup(cmd *exec.Cmd) { setProcessGroupOS(cmd) }

// killProcessGroup terminates the server and its children.
func killProcessGroup(cmd *exec.Cmd) { killProcessGroupOS(cmd) }
