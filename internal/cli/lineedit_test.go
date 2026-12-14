package cli

import (
	"bufio"
	"os"
	"strings"
	"testing"
)

func TestPushHistoryDedupAndTrim(t *testing.T) {
	le := &LineEditor{maxHist: 3}
	le.pushHistory("  hello  ")
	le.pushHistory("hello") // consecutive duplicate, dropped
	le.pushHistory("world")
	le.pushHistory("") // empty, dropped

	if len(le.history) != 2 {
		t.Fatalf("history len = %d, want 2", len(le.history))
	}
	if le.history[0] != "hello" || le.history[1] != "world" {
		t.Fatalf("history = %v", le.history)
	}
}

func TestPushHistoryCap(t *testing.T) {
	le := &LineEditor{maxHist: 2}
	for _, s := range []string{"a", "b", "c"} {
		le.pushHistory(s)
	}
	if len(le.history) != 2 || le.history[0] != "b" || le.history[1] != "c" {
		t.Fatalf("history = %v, want [b c]", le.history)
	}
}

func TestNavigateHistory(t *testing.T) {
	le := &LineEditor{maxHist: 10}
	le.pushHistory("one")
	le.pushHistory("two")

	buf := []rune("draft")
	cursor := len(buf)
	le.histIdx = len(le.history)
	le.draft = ""

	le.navigateHistory(-1, &buf, &cursor) // up -> "two"
	if string(buf) != "two" || cursor != 3 {
		t.Fatalf("up: buf=%q cursor=%d", string(buf), cursor)
	}
	le.navigateHistory(-1, &buf, &cursor) // up -> "one"
	if string(buf) != "one" {
		t.Fatalf("up twice: buf=%q", string(buf))
	}
	le.navigateHistory(-1, &buf, &cursor) // clamped at oldest
	if string(buf) != "one" {
		t.Fatalf("clamp: buf=%q", string(buf))
	}
	le.navigateHistory(+1, &buf, &cursor)
	le.navigateHistory(+1, &buf, &cursor) // back to live draft
	if string(buf) != "draft" || cursor != 5 {
		t.Fatalf("down to draft: buf=%q cursor=%d", string(buf), cursor)
	}
}

func TestApplyEscapeDelete(t *testing.T) {
	le := &LineEditor{out: os.Stdout}
	buf := []rune("abc")
	cursor := 1
	le.applyEscape("[3~", &buf, &cursor) // Delete key removes 'b'
	if string(buf) != "ac" || cursor != 1 {
		t.Fatalf("delete: buf=%q cursor=%d", string(buf), cursor)
	}
}

func TestReadEscapeFinalByte(t *testing.T) {
	le := &LineEditor{out: os.Stdout}
	r := strings.NewReader("[A")
	seq, err := le.readEscape(bufio.NewReader(r))
	if err != nil || seq != "[A" {
		t.Fatalf("seq=%q err=%v", seq, err)
	}
}
