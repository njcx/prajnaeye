//go:build windows

package mcp

import "os/exec"

func setProcessGroupOS(cmd *exec.Cmd) {}

func killProcessGroupOS(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
