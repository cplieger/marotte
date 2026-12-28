package kirosession

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Liveness constants mirror KAS's RunLivenessMonitor and claimMarker.
const (
	// stampStaleAfter is KAS's staleAfterMs (4.5 beats of 30 s): a beat or lease stamp from another host, or one
	// whose processes are alive, is live this long after its last write.
	stampStaleAfter = 135 * time.Second
	// claimTTL is KAS's claimTtlMs: a run.claim younger than this refuses another claimant.
	claimTTL = 30 * time.Second
)

const (
	runBeatName     = "run.beat"
	runClaimName    = "run.claim"
	leasesDirName   = "session-leases"
	leaseFileSuffix = ".lease"
)

// procAlive reports whether a process with this pid exists on this host. A var so a test can name a dead pid.
var procAlive = func(pid int) bool {
	_, err := os.Stat("/proc/" + strconv.Itoa(pid))
	return err == nil
}

// hostID is KAS's hostId for this host (os.hostname()). A var so a test can stamp a foreign host.
var hostID = func() string {
	h, _ := os.Hostname()
	return h
}

// ownerStamp is the part of KAS's beat, claim and lease stamps the liveness rule reads.
type ownerStamp struct {
	HostID    string `json:"hostId"`
	PID       int    `json:"pid"`
	ParentPID int    `json:"parentPid"`
}

// ownerLive answers whether the stamp at path holds its run or session, by KAS's rule: on this host it is stale at
// once when its pid, or its parent pid other than 1, is gone; otherwise it is live while younger than
// stampStaleAfter. An absent stamp holds nothing; one that cannot be read or decoded holds (doubt retains).
func ownerLive(path string, now time.Time) bool {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	var st ownerStamp
	if err != nil || json.Unmarshal(data, &st) != nil {
		return true
	}
	if st.HostID != "" && st.HostID == hostID() {
		if st.PID > 0 && !procAlive(st.PID) {
			return false
		}
		if st.ParentPID > 1 && !procAlive(st.ParentPID) {
			return false
		}
	}
	return now.Sub(info.ModTime()) < stampStaleAfter
}

// claimLive answers whether a run.claim at path refuses another claimant: KAS judges a claim by its mtime alone. A
// claim that cannot be stat'ed holds.
func claimLive(path string, now time.Time) bool {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	return err != nil || now.Sub(info.ModTime()) < claimTTL
}

// inHands reports whether an engine holds the run in dir: a live run.beat or run.claim.
func inHands(dir string, now time.Time) bool {
	return ownerLive(filepath.Join(dir, runBeatName), now) || claimLive(filepath.Join(dir, runClaimName), now)
}
