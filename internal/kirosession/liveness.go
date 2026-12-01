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

// Liveness constants mirror KAS 3.5.0's RunLivenessMonitor and claimMarker.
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
	runCleanupName  = "checkpoint-cleanup.json"
	leasesDirName   = "session-leases"
	cleanupSettled  = "settled"
	stopByUser      = "user"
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

// settleNeeded is KAS's checkpointRunAvailability (BI in the 3.5.0 bundle): only a completed run, or one a user
// cancel aborted, has its checkpoint cleanup settled after the terminal write. A failed run, or an unattributed
// abort, keeps its cleanup pending for good.
func settleNeeded(s *RunState) bool {
	return s.Status == "completed" || s.Status == "aborted" && s.StopInitiator == stopByUser
}

// cleanupState is what cleanupSettledFor found.
type cleanupState int

const (
	cleanupDone cleanupState = iota
	cleanupPending
	cleanupUnreadable
)

// cleanupSettledFor reads runDir's checkpoint-cleanup.json against s, whose state file has mtime stateMod. KAS
// settles it about 100 ms after the terminal write, under a fresh run.claim, so between the beat's removal and that
// claim a pending file is the only sign KAS still holds the run.
func cleanupSettledFor(runDir string, s *RunState, stateMod time.Time) cleanupState {
	if !settleNeeded(s) {
		return cleanupDone
	}
	path := filepath.Join(runDir, runCleanupName)
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cleanupDone
	}
	if err != nil {
		return cleanupUnreadable
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cleanupUnreadable
	}
	var c struct {
		Cleanup struct {
			Phase string `json:"phase"`
		} `json:"cleanup"`
	}
	if json.Unmarshal(data, &c) != nil {
		return cleanupUnreadable
	}
	if c.Cleanup.Phase == cleanupSettled && !info.ModTime().Before(stateMod) {
		return cleanupDone
	}
	return cleanupPending
}
