package bridge

import (
	"errors"
	"slices"
	"strconv"
	"syscall"
	"testing"

	"github.com/cplieger/go/core/slogx/capture"
)

type unreachablePipe struct{}

func (unreachablePipe) SyscallConn() (syscall.RawConn, error) {
	return nil, errors.New("no descriptor")
}

type silentConn struct{}

func (silentConn) Control(func(uintptr)) error             { return errors.New("closed") }
func (silentConn) Read(func(uintptr) bool) error           { return errors.New("closed") }
func (silentConn) Write(func(uintptr) bool) error          { return errors.New("closed") }
func (s silentConn) SyscallConn() (syscall.RawConn, error) { return s, nil }

// When the pipe cannot say how much it holds unread at the answer, no stderr byte can be placed after the reply, so
// every byte, read before or after the answer, is counted and none is logged.
func TestEarlyStderr_TextItCannotOrderStaysUnlogged(t *testing.T) {
	cases := map[string]fdConn{
		"a pipe without a descriptor":       unreachablePipe{},
		"a descriptor that cannot say more": silentConn{},
	}
	for name, pipe := range cases {
		t.Run(name, func(t *testing.T) {
			logs := capture.Default(t)
			var emitted []string
			var h earlyStderr
			h.hold(pipe, 3)
			h.attach(stderrLines{emit: func(line string, _ int) { emitted = append(emitted, line) }})
			held, after := []byte("held-marker line\n"), []byte("after the answer\n")
			h.took(held)
			h.answer()
			h.took(after)
			h.exited()
			h.reapedWith("exit_code=0", false)
			if !slices.Equal(emitted, nil) {
				t.Errorf("emitted %q, want nothing", emitted)
			}
			if v, ok := logs.AttrValue(earlyStderrMsg, "stderr_bytes"); !ok || v != strconv.Itoa(len(held)+len(after)) {
				t.Errorf("stderr_bytes = %q (%v), want %d", v, ok, len(held)+len(after))
			}
			if v, ok := logs.AttrValue(earlyStderrMsg, "generation"); !ok || v != "3" {
				t.Errorf("generation = %q (%v), want 3", v, ok)
			}
		})
	}
}
