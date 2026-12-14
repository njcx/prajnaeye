package tools

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
)

func contextWithTimeout(ctx context.Context, seconds int) (context.Context, context.CancelFunc) {
	if seconds <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
}

// limitedBuffer keeps at most max bytes while tracking truncation.
type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	max       int
	truncated bool
}

func newLimitedBuffer(max int) *limitedBuffer {
	return &limitedBuffer{max: max}
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	remaining := l.max - l.buf.Len()
	if remaining <= 0 {
		l.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		l.buf.Write(p[:remaining])
		l.truncated = true
		return len(p), nil
	}
	return l.buf.Write(p)
}

func (l *limitedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *limitedBuffer) Truncated() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.truncated
}

// runCommand executes a bash command and captures combined output.
func (b *BashTool) runCommand(ctx context.Context, command, cwd string) (Result, error) {
	limit := b.OutputLimit
	if limit <= 0 {
		limit = 128 * 1024
	}
	out := newLimitedBuffer(limit)

	cmd := exec.CommandContext(ctx, "bash", "-lc", command)
	cmd.Dir = cwd
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Stdin = nil

	// Put the child in its own process group so timeouts kill grandchildren too.
	setProcessGroup(cmd)

	start := time.Now()
	err := cmd.Start()
	if err != nil {
		return ErrorResult("failed to start bash: %v", err), nil
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var waitErr error
	select {
	case waitErr = <-done:
	case <-ctx.Done():
		killProcessGroup(cmd)
		<-done
		partial := strings.TrimRight(out.String(), "\n")
		msg := fmt.Sprintf("command timed out or was cancelled after %s", time.Since(start).Round(time.Millisecond))
		if partial != "" {
			msg += "\n\npartial output:\n" + partial
		}
		return ErrorResult("%s", msg), nil
	}

	duration := time.Since(start).Round(time.Millisecond)
	output := strings.TrimRight(out.String(), "\n")
	if out.Truncated() {
		output += fmt.Sprintf("\n... output truncated at %d bytes", limit)
	}

	exitCode := 0
	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			return ErrorResult("command failed: %v", waitErr), nil
		}
	}

	if output == "" {
		output = "(no output)"
	}
	res := Result{Output: output, Display: fmt.Sprintf("bash (%s, exit %d)", duration, exitCode)}
	if exitCode != 0 {
		res.Output = fmt.Sprintf("%s\n\nexit code: %d", output, exitCode)
		res.IsError = true
	}
	return res, nil
}
