package bridge

import (
	"bytes"
	"os"
	"strconv"
	"testing"

	"github.com/cplieger/go/slogx/capture"
)

type fixedStdout struct {
	n  int64
	ok bool
}

func (s fixedStdout) written() (int64, bool) { return s.n, s.ok }

// heldWith is a hold over an empty real stderr pipe whose stdout count is stdout, recording what it forwards.
func heldWith(t *testing.T, stdout fixedStdout) (h *earlyStderr, emitted *[]string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	h, emitted = &earlyStderr{}, &[]string{}
	h.hold(r, stdout, 3)
	h.attach(stderrLines{emit: func(line string) { *emitted = append(*emitted, line) }})
	return h, emitted
}

// Text the hold cannot order against the reply (a stdout count the descriptor does not give, or more than the hold
// keeps waiting) stays unlogged and is counted, and what it reads after the answer is still forwarded.
func TestEarlyStderr_TextItCannotOrderStaysUnlogged(t *testing.T) {
	cases := map[string]struct {
		stdout fixedStdout
		held   []byte
	}{
		"an unknown stdout count": {stdout: fixedStdout{n: 5}, held: []byte("held-marker line\n")},
		"past the pending bound":  {stdout: fixedStdout{n: 5, ok: true}, held: append(bytes.Repeat([]byte("x"), maxPendingStderr), '\n')},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			logs := capture.Default(t)
			h, emitted := heldWith(t, tc.stdout)
			h.took(tc.held)
			h.answer(1)
			h.took([]byte("after the answer\n"))
			if len(*emitted) != 1 || (*emitted)[0] != "after the answer" {
				t.Errorf("emitted %d lines, want only the line read after the answer", len(*emitted))
			}
			if v, ok := logs.AttrValue(earlyStderrMsg, "stderr_bytes"); !ok || v != strconv.Itoa(len(tc.held)) {
				t.Errorf("stderr_bytes = %q (%v), want %d", v, ok, len(tc.held))
			}
			if v, ok := logs.AttrValue(earlyStderrMsg, "generation"); !ok || v != "3" {
				t.Errorf("generation = %q (%v), want 3", v, ok)
			}
		})
	}
}
