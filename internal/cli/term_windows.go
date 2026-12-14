//go:build windows

package cli

import (
	"errors"
	"os"
)

// termState is a placeholder on Windows; the line editor falls back to plain
// line reading there.
type termState struct{}

// makeRaw is not implemented on Windows; callers fall back to buffered input.
func makeRaw(f *os.File) (*termState, error) {
	return nil, errors.New("raw mode not supported on windows")
}

// restore is a no-op on Windows.
func restore(f *os.File, state *termState) error { return nil }
