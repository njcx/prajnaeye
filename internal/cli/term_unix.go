//go:build !windows

package cli

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

// termState holds the terminal attributes saved before entering raw mode.
type termState struct {
	termios syscall.Termios
}

func ioctlReadConst() uintptr {
	if runtime.GOOS == "linux" {
		return 0x5401 // TCGETS
	}
	return 0x40487413 // TIOCGETA (darwin, bsd)
}

func ioctlWriteConst() uintptr {
	if runtime.GOOS == "linux" {
		return 0x5402 // TCSETS
	}
	return 0x80487414 // TIOCSETA (darwin, bsd)
}

func ioctl(fd uintptr, req uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall6(syscall.SYS_IOCTL, fd, req, uintptr(arg), 0, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

// makeRaw puts the terminal into raw mode and returns the previous state.
// Raw mode: no canonical line buffering, no echo, no signal generation, so
// key presses can be read one byte at a time for line editing.
func makeRaw(f *os.File) (*termState, error) {
	var oldState syscall.Termios
	if err := ioctl(f.Fd(), ioctlReadConst(), unsafe.Pointer(&oldState)); err != nil {
		return nil, err
	}
	raw := oldState
	raw.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0
	if err := ioctl(f.Fd(), ioctlWriteConst(), unsafe.Pointer(&raw)); err != nil {
		return nil, err
	}
	return &termState{termios: oldState}, nil
}

// restore puts the terminal back into its saved state.
func restore(f *os.File, state *termState) error {
	if state == nil {
		return nil
	}
	return ioctl(f.Fd(), ioctlWriteConst(), unsafe.Pointer(&state.termios))
}
