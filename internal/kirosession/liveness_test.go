package kirosession

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestOwnerLive(t *testing.T) {
	const deadPID, livePID = 999_999_991, 4242
	t.Cleanup(restoreLiveness())
	procAlive = func(pid int) bool { return pid != deadPID }
	hostID = func() string { return "this-host" }
	stamp := func(host string, pid, parent int) string {
		return `{"v":1,"hostId":"` + host + `","pid":` + strconv.Itoa(pid) + `,"parentPid":` + strconv.Itoa(parent) + `}`
	}
	for _, tc := range []struct {
		name, body string
		age        time.Duration
		want       bool
	}{
		{name: "same host, live pid, fresh", body: stamp("this-host", livePID, 1), age: time.Second, want: true},
		{name: "same host, dead pid", body: stamp("this-host", deadPID, 1), age: time.Second},
		{name: "same host, dead parent pid", body: stamp("this-host", livePID, deadPID), age: time.Second},
		{name: "same host, parent pid 1 is ignored", body: stamp("this-host", livePID, 1), age: 10 * time.Second, want: true},
		{name: "same host, live pids, older than 135 s", body: stamp("this-host", livePID, 1), age: 136 * time.Second},
		{name: "other host at 134 s", body: stamp("other", deadPID, deadPID), age: 134 * time.Second, want: true},
		{name: "other host at 136 s", body: stamp("other", deadPID, deadPID), age: 136 * time.Second},
		{name: "an undecodable stamp holds", body: "{", age: time.Hour, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), runBeatName)
			writeFile(t, p, tc.body)
			now := time.Now()
			setMtime(t, p, now.Add(-tc.age))
			if got := ownerLive(p, now); got != tc.want {
				t.Errorf("ownerLive() = %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("an absent stamp holds nothing", func(t *testing.T) {
		if ownerLive(filepath.Join(t.TempDir(), runBeatName), time.Now()) {
			t.Error("ownerLive() = true for no file")
		}
	})
}

func TestClaimLive(t *testing.T) {
	for _, tc := range []struct {
		age  time.Duration
		want bool
	}{{29 * time.Second, true}, {31 * time.Second, false}} {
		// A claim is judged by its age alone, also while the process it names lives.
		for _, body := range []string{"{}", liveStamp()} {
			p := filepath.Join(t.TempDir(), runClaimName)
			writeFile(t, p, body)
			now := time.Now()
			setMtime(t, p, now.Add(-tc.age))
			if got := claimLive(p, now); got != tc.want {
				t.Errorf("claimLive() of %s at %v = %v, want %v", body, tc.age, got, tc.want)
			}
		}
	}
}

// restoreLiveness puts back the production seams a test replaced.
func restoreLiveness() func() {
	alive, host := procAlive, hostID
	return func() { procAlive, hostID = alive, host }
}
