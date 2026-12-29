package agent

import (
	"testing"
)

func TestByteRing_Empty(t *testing.T) {
	t.Parallel()
	r := newByteRing(64)
	got := r.Bytes()
	if len(got) != 0 {
		t.Errorf("empty ring returned %d bytes", len(got))
	}
}

func TestByteRing_PartialFill(t *testing.T) {
	t.Parallel()
	r := newByteRing(64)
	r.write([]byte("hello"))
	got := r.Bytes()
	if string(got) != "hello" {
		t.Errorf("got %q, want %q", got, "hello")
	}
}

func TestByteRing_Wrap(t *testing.T) {
	t.Parallel()
	r := newByteRing(8)
	r.write([]byte("ABCDEFGH")) // fills exactly
	r.write([]byte("IJ"))       // wraps: overwrites A,B
	got := r.Bytes()
	if string(got) != "CDEFGHIJ" {
		t.Errorf("got %q, want %q", got, "CDEFGHIJ")
	}
}

func TestByteRing_MultiWrap(t *testing.T) {
	t.Parallel()
	r := newByteRing(4)
	// More than twice the buffer.
	r.write([]byte("ABCDEFGHIJ"))
	got := r.Bytes()
	if string(got) != "GHIJ" {
		t.Errorf("got %q, want %q", got, "GHIJ")
	}
}

func TestKillShell_NoShellIsOK(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	h.shellMgr.kill(t.Context())
}

func FuzzByteRing(f *testing.F) {
	f.Add([]byte("hello"))
	f.Add([]byte("ABCDEFGHIJ"))
	f.Add(make([]byte, 128))

	f.Fuzz(func(t *testing.T, data []byte) {
		const bufSize = 64
		r := newByteRing(bufSize)

		chunkSize := 7
		var totalWritten []byte
		for i := 0; i < len(data); i += chunkSize {
			end := min(i+chunkSize, len(data))
			r.write(data[i:end])
			totalWritten = append(totalWritten, data[i:end]...)
		}

		got := r.Bytes()
		// Bytes() returns the last min(total_written, bufSize) bytes.
		wantLen := min(len(totalWritten), bufSize)
		if len(got) != wantLen {
			t.Fatalf("Bytes() len=%d, want %d", len(got), wantLen)
		}
		tail := totalWritten[len(totalWritten)-wantLen:]
		if string(got) != string(tail) {
			t.Fatalf("Bytes() content mismatch:\n got: %q\nwant: %q", got, tail)
		}
	})
}
