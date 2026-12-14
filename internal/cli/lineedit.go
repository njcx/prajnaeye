package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
)

// LineEditor reads lines with interactive editing: cursor movement, insert,
// delete, and history navigation (up/down arrows). It needs the terminal in
// raw mode, which it enters and exits around each read.
type LineEditor struct {
	in       *os.File
	plain    *bufio.Reader
	out      io.Writer
	history  []string
	histIdx  int // index into history while navigating; len(history) = live buffer
	draft    string
	maxHist  int
	rawReady bool // raw mode is available on this platform
}

// NewLineEditor builds a line editor bound to stdin/stdout.
func NewLineEditor() *LineEditor {
	le := &LineEditor{
		in:      os.Stdin,
		out:     os.Stdout,
		maxHist: 500,
	}
	le.rawReady = le.probeRaw()
	return le
}

// probeRaw checks whether the terminal supports raw mode. When stdin is not
// a TTY (pipe, redirect) or the platform lacks support, the editor falls back
// to plain buffered line reads.
func (le *LineEditor) probeRaw() bool {
	state, err := makeRaw(le.in)
	if err != nil {
		return false
	}
	_ = restore(le.in, state)
	return true
}

// ReadLine displays the prompt and returns the entered line. Returns
// io.EOF when the stream ends (Ctrl-D on empty line).
func (le *LineEditor) ReadLine(prompt string) (string, error) {
	if !le.rawReady {
		return le.readLineFallback(prompt)
	}

	restoreFn, err := le.enterRaw()
	if err != nil {
		return le.readLineFallback(prompt)
	}
	defer restoreFn()

	fmt.Fprint(le.out, prompt)

	buf := []rune{}
	cursor := 0
	le.histIdx = len(le.history)
	le.draft = ""

	reader := bufio.NewReaderSize(le.in, 32)
	for {
		r, _, err := reader.ReadRune()
		if err != nil {
			fmt.Fprintln(le.out)
			if err == io.EOF && len(buf) > 0 {
				return string(buf), nil
			}
			return "", err
		}

		if r == 0x1b { // escape sequence
			seq, err := le.readEscape(reader)
			if err != nil {
				return "", err
			}
			le.applyEscape(seq, &buf, &cursor)
			le.refresh(prompt, buf, cursor)
			continue
		}

		switch r {
		case '\r', '\n': // Enter
			fmt.Fprintln(le.out)
			line := string(buf)
			le.pushHistory(line)
			return line, nil

		case 0x7f, 0x08: // Backspace
			if cursor > 0 {
				buf = append(buf[:cursor-1], buf[cursor:]...)
				cursor--
				le.refresh(prompt, buf, cursor)
			}

		case 0x03: // Ctrl-C: abort current line
			fmt.Fprintf(le.out, "^C\n%s", prompt)
			buf = buf[:0]
			cursor = 0
			le.histIdx = len(le.history)
			le.draft = ""

		case 0x04: // Ctrl-D: EOF on empty line
			if len(buf) == 0 {
				fmt.Fprintln(le.out)
				return "", io.EOF
			}
			if cursor < len(buf) { // non-empty: delete forward
				buf = append(buf[:cursor], buf[cursor+1:]...)
				le.refresh(prompt, buf, cursor)
			}

		case 0x15: // Ctrl-U: clear line
			buf = buf[:0]
			cursor = 0
			le.refresh(prompt, buf, cursor)

		case 0x17: // Ctrl-W: delete word before cursor
			for cursor > 0 && buf[cursor-1] == ' ' {
				buf = append(buf[:cursor-1], buf[cursor:]...)
				cursor--
			}
			for cursor > 0 && buf[cursor-1] != ' ' {
				buf = append(buf[:cursor-1], buf[cursor:]...)
				cursor--
			}
			le.refresh(prompt, buf, cursor)

		case 0x01: // Ctrl-A: home
			cursor = 0
			le.refresh(prompt, buf, cursor)

		case 0x05: // Ctrl-E: end
			cursor = len(buf)
			le.refresh(prompt, buf, cursor)

		case 0x0b: // Ctrl-K: kill to end of line
			buf = buf[:cursor]
			le.refresh(prompt, buf, cursor)

		default:
			if r < 0x20 {
				continue
			}
			buf = append(buf[:cursor], append([]rune{r}, buf[cursor:]...)...)
			cursor++
			le.refresh(prompt, buf, cursor)
		}
	}
}

func (le *LineEditor) enterRaw() (func(), error) {
	state, err := makeRaw(le.in)
	if err != nil {
		return nil, err
	}
	return func() { _ = restore(le.in, state) }, nil
}

// readEscape consumes the rest of an escape sequence (CSI ... final byte).
// Returns the sequence without the leading ESC, e.g. "[A" for up arrow.
// CSI grammar: parameter bytes 0x30-0x3F, intermediate bytes 0x20-0x2F,
// then one final byte 0x40-0x7E.
func (le *LineEditor) readEscape(reader *bufio.Reader) (string, error) {
	var sb strings.Builder
	b, err := reader.ReadByte()
	if err != nil {
		return "", err
	}
	sb.WriteByte(b)
	// Single-char escape (e.g. ESC O A or plain ESC) — bail out early.
	if b != '[' && b != 'O' {
		return sb.String(), nil
	}
	for i := 0; i < 8; i++ {
		b, err := reader.ReadByte()
		if err != nil {
			return "", err
		}
		sb.WriteByte(b)
		if b >= 0x40 && b <= 0x7e { // final byte
			break
		}
	}
	return sb.String(), nil
}

// applyEscape mutates buf/cursor according to an escape sequence.
func (le *LineEditor) applyEscape(seq string, buf *[]rune, cursor *int) {
	if len(seq) < 2 || seq[0] != '[' {
		return
	}
	p := *buf
	switch seq[len(seq)-1] {
	case 'A': // up
		le.navigateHistory(-1, buf, cursor)
	case 'B': // down
		le.navigateHistory(+1, buf, cursor)
	case 'C': // right
		if *cursor < len(p) {
			*cursor++
			fmt.Fprint(le.out, "\033[C")
		}
	case 'D': // left
		if *cursor > 0 {
			*cursor--
			fmt.Fprint(le.out, "\033[D")
		}
	case 'H': // home
		*cursor = 0
	case 'F': // end
		*cursor = len(p)
	case '~':
		if len(seq) >= 3 && seq[1] == '3' && *cursor < len(p) { // Delete key
			*buf = append(p[:*cursor], p[*cursor+1:]...)
		}
	}
}

// navigateHistory replaces the buffer with an older/newer history entry.
func (le *LineEditor) navigateHistory(dir int, buf *[]rune, cursor *int) {
	n := len(le.history)
	if n == 0 {
		return
	}
	if le.histIdx == n {
		le.draft = string(*buf)
	}
	idx := le.histIdx + dir
	if idx < 0 {
		idx = 0
	}
	if idx > n {
		idx = n
	}
	le.histIdx = idx
	var line string
	if idx == n {
		line = le.draft
	} else {
		line = le.history[idx]
	}
	*buf = []rune(line)
	*cursor = len(*buf)
}

// refresh repaints prompt + buffer and positions the cursor.
func (le *LineEditor) refresh(prompt string, buf []rune, cursor int) {
	fmt.Fprint(le.out, "\r\033[K")
	fmt.Fprint(le.out, prompt)
	fmt.Fprint(le.out, string(buf))
	if back := len(buf) - cursor; back > 0 {
		fmt.Fprintf(le.out, "\033[%dD", back)
	}
}

// pushHistory appends a non-empty line, deduplicating consecutive entries.
func (le *LineEditor) pushHistory(line string) {
	line = strings.TrimSpace(line)
	if line == "" {
		return
	}
	if n := len(le.history); n > 0 && le.history[n-1] == line {
		return
	}
	le.history = append(le.history, line)
	if len(le.history) > le.maxHist {
		le.history = le.history[len(le.history)-le.maxHist:]
	}
}

// readLineFallback reads a plain line when raw mode is unavailable.
func (le *LineEditor) readLineFallback(prompt string) (string, error) {
	fmt.Fprint(le.out, prompt)
	if le.plain == nil {
		le.plain = bufio.NewReader(le.in)
	}
	line, err := le.plain.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	line = strings.TrimRight(line, "\r\n")
	le.pushHistory(line)
	return line, nil
}
