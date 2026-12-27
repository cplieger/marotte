// Package procgroup signals a spawned command's whole process group or session
// instead of just its head.
//
// Every consumer must spawn the command with SysProcAttr Setsid or Setpgid
// (OwnSession does the former for a one-shot); a session leader also leads its
// group. Without either the child inherits marotte's OWN group and session, and
// the leader guards here are all that stand between a teardown and marotte
// signalling itself.
package procgroup

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// OwnSession makes an unstarted cmd lead its own session, has its context's cancel SIGKILL every
// group in that session (KillSession), and sets cmd.WaitDelay. The session keeps a group or session
// id read inside the command from naming marotte's own. WaitDelay starts at the cancel or at the
// command's exit, whichever comes first, and then closes the pipes a leftover child still holds;
// after a clean exit with no cancel, Wait reports that as exec.ErrWaitDelay, which a caller whose
// command may background a child (a git hook) treats as success.
func OwnSession(cmd *exec.Cmd, waitDelay time.Duration) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		// os/exec can run Cancel after its reap, when the pid may name a stranger's session; Signal
		// then answers os.ErrProcessDone, which os/exec takes as an exit it had not yet seen.
		if err := cmd.Process.Signal(syscall.Signal(0)); err != nil {
			return err
		}
		if KillSession(cmd.Process.Pid, syscall.SIGKILL) == nil {
			return nil
		}
		return cmd.Process.Signal(syscall.SIGKILL)
	}
	cmd.WaitDelay = waitDelay
}

// Kill signals p's whole process group, falling back to the head alone when p is
// not its own group leader. A command that setsid()s still escapes the group.
//
// The head alone leaks the tree: an agent-chosen command need never read stdin,
// and kiro-cli 2.18.0 leaves its node child reparented to init even with stdin
// closed. The pgid == pid guard is load-bearing — without Setsid or Setpgid the
// child inherits marotte's own group, so Kill(-pgid, sig) would signal marotte itself.
func Kill(p *os.Process, sig syscall.Signal) error {
	pgid, err := syscall.Getpgid(p.Pid)
	if err == nil && owns(p.Pid, pgid) {
		if gErr := syscall.Kill(-pgid, sig); gErr == nil {
			return nil
		}
	}
	// Not its own leader (the group is OURS), already reaped, or the group signal
	// failed: the head is the only safe target left.
	return p.Signal(sig)
}

// GroupOf reports the process group p leads, and false when it leads none. Read
// it BEFORE the signal that empties the group: the head can be reaped the instant
// it dies and getpgid(2) then answers ESRCH, leaving nothing to wait on in
// exactly the case where teardown worked.
func GroupOf(p *os.Process) (pgid int, ok bool) {
	pgid, err := syscall.Getpgid(p.Pid)
	if err != nil || !owns(p.Pid, pgid) {
		return 0, false
	}
	return pgid, true
}

// waitGonePoll is the interval between WaitGone's /proc sweeps: an ordinary
// teardown returns in one or two, a full-budget wait in a handful.
const waitGonePoll = 20 * time.Millisecond

// WaitGone blocks until pgid's process group holds no LIVE member, bounded by
// budget. A false return is worth a log line and nothing more; the signal has
// already been sent.
//
// A ZOMBIE counts as gone, which is why this reads /proc rather than polling
// kill(-pgid, 0): an unreaped member is still signallable, and a caller's own
// child stays a zombie until the caller's Wait, which runs after this wait, so
// that probe would burn the budget on every teardown that WORKED.
func WaitGone(pgid int, budget time.Duration) bool {
	return waitEmpty(budget, func() bool { return !groupHasLiveMember(pgid) })
}

// WaitSessionGone is WaitGone for session sid, every group in it included. A sid at or below 1
// answers true at once, as WaitGone does for such a pgid. It sees only what liveProcs reads.
func WaitSessionGone(sid int, budget time.Duration) bool {
	return waitEmpty(budget, func() bool { return sessionLiveMembers(sid) == 0 })
}

func waitEmpty(budget time.Duration, empty func() bool) bool {
	deadline := time.Now().Add(budget)
	for {
		if empty() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(waitGonePoll)
	}
}

// SessionOf reports the session p leads, and false when it leads none. Read it before the
// signal that empties the session, for the reason GroupOf gives.
func SessionOf(p *os.Process) (sid int, ok bool) {
	sid, err := unix.Getsid(p.Pid)
	if err != nil || !owns(p.Pid, sid) {
		return 0, false
	}
	return sid, true
}

// errSessionRefused is KillSession declining a session it must not or need not signal.
var errSessionRefused = errors.New("procgroup: refusing to signal session")

// killSessionSweeps bounds KillSession's SIGKILL sweeps. A member can leave a group between the
// sweep that finds the group and its signal, so with SIGKILL each member found is signalled too and
// the sweep repeats while it finds a member not yet signalled; the bound keeps a tree that forks
// faster than it dies from holding the caller. Another signal goes once, to the groups one sweep
// finds: a later sweep could also reach the processes a member starts on that signal, such as its
// cleanup.
const killSessionSweeps = 8

// KillSession signals every process group a /proc read finds in session sid, which reaches a member
// that left its parent's group (GNU timeout calls setpgid) but not one that had called setsid itself.
// SIGKILL also goes to each member found, and the read repeats while it finds a new one; another
// signal goes once, to the groups one read finds. It is best effort against a tree that forks as it
// dies and against a read that misses an entry, so a caller that must know asks WaitSessionGone. It
// refuses ids at or below 1, the caller's own session (and so its own group), and a session with no
// live member. Once the leader is reaped and the session empties, sid can name a later session: a
// caller that reaped the leader must not call it.
func KillSession(sid int, sig syscall.Signal) error {
	if self, err := unix.Getsid(0); sid <= 1 || err != nil || sid == self {
		return fmt.Errorf("%w %d: init's or the caller's own", errSessionRefused, sid)
	}
	k := &sessionKill{sid: sid, sig: sig, groups: map[int]bool{}, members: map[int]bool{}}
	sweeps := 1
	if sig == syscall.SIGKILL {
		sweeps = killSessionSweeps
	}
	for range sweeps {
		if !k.sweep() {
			break
		}
	}
	if len(k.groups) == 0 {
		return fmt.Errorf("%w %d: no live member", errSessionRefused, sid)
	}
	return k.first
}

// sessionKill is one KillSession call: the groups and members it signalled, and its first error.
type sessionKill struct {
	groups, members map[int]bool
	first           error
	sid             int
	sig             syscall.Signal
}

// sweep signals the group of each session member it finds not yet signalled, once per group, and with SIGKILL the
// member too. It reports whether it found such a member.
func (k *sessionKill) sweep() bool {
	found := false
	for pid, st := range liveProcs() {
		if st.session != k.sid || st.pgrp <= 1 || k.members[pid] {
			continue
		}
		k.members[pid], found = true, true
		// The pid before its group, so this member's own group signal cannot have freed the pid. An
		// earlier group signal of this sweep can still have killed it, and its reaped pid is reused
		// only if the pid space wraps within the call.
		if k.sig == syscall.SIGKILL {
			k.signal(pid)
		}
		if !k.groups[st.pgrp] {
			k.groups[st.pgrp] = true
			k.signal(-st.pgrp)
		}
	}
	return found
}

// signal sends k.sig to id, a pid or a negated group id, keeping the first error but ESRCH: the group emptied, or
// the member exited, between the sweep and its signal.
func (k *sessionKill) signal(id int) {
	if err := syscall.Kill(id, k.sig); err != nil && !errors.Is(err, syscall.ESRCH) && k.first == nil {
		k.first = err
	}
}

// sessionLiveMembers counts sid's members in a state other than zombie, 0 for an id at or below 1.
func sessionLiveMembers(sid int) int {
	if sid <= 1 {
		return 0
	}
	n := 0
	for _, st := range liveProcs() {
		if st.session == sid {
			n++
		}
	}
	return n
}

// groupHasLiveMember reports whether any process in pgid is in a state other than
// zombie. A pgid at or below 1 answers false without walking anything: 0 is the
// caller's own group to kill(2) and 1 is init's, so a caller that lost its pgid
// would otherwise wait on the whole container.
func groupHasLiveMember(pgid int) bool {
	return LiveMembers(pgid) > 0
}

// LiveMembers counts pgid's members in a state other than zombie, 0 for an id at or below 1.
// An unreadable /proc counts 0: "still alive" would burn every waiter's whole budget for no
// information.
func LiveMembers(pgid int) int {
	if pgid <= 1 {
		return 0
	}
	n := 0
	for _, st := range liveProcs() {
		if st.pgrp == pgid {
			n++
		}
	}
	return n
}

// Group is a process group GroupsBelow or SessionLed found. leader is its leader's start time
// (/proc stat field 22), 0 when that stat could not be read, commonly because the leader was
// already reaped: Stale uses it to tell the group from a later one that reuses the id once this one
// empties. session says the id is also the session's (the leader had called setsid), so the
// Group's kill, wait and count cover every group in that session.
type Group struct {
	ID      int
	leader  uint64
	session bool
}

// WaitGone is the package WaitGone for g, or WaitSessionGone when g's leader led its session.
func (g Group) WaitGone(budget time.Duration) bool {
	if g.session {
		return WaitSessionGone(g.ID, budget)
	}
	return WaitGone(g.ID, budget)
}

// Live counts g's members in a state other than zombie, across its session when its leader led one.
func (g Group) Live() int {
	if g.session {
		return sessionLiveMembers(g.ID)
	}
	return LiveMembers(g.ID)
}

// Stale reports whether g's id now names a later group: a process exists at that pid with another
// start time. The kernel reserves a group's id while any member lives, so such a process cannot be
// one of g's. No process at the id is not stale: that is a group whose leader was reaped.
func (g Group) Stale() bool {
	st, ok := readStat(g.ID)
	return ok && st.start != g.leader
}

// LedBy reports whether g's leader is still the live process GroupsBelow stamped and a child of parent, so its pid
// names that child and no later process.
func (g Group) LedBy(parent int) bool {
	st, ok := readStat(g.ID)
	return ok && st.start == g.leader && st.state != 'Z' && st.ppid == parent
}

func stampGroup(pgid int) Group {
	st, _ := readStat(pgid)
	return Group{ID: pgid, leader: st.start}
}

// SessionLed reports the session p leads as a stamped Group, and false when it leads none. Read it
// before the signal that empties the session, for the reason GroupOf gives.
func SessionLed(p *os.Process) (Group, bool) {
	sid, ok := SessionOf(p)
	if !ok {
		return Group{}, false
	}
	g := stampGroup(sid)
	g.session = true
	return g, true
}

// GroupsBelow reports the distinct process groups of root's live descendants, leaving out root's
// own group, the caller's group and any id at or below 1, so every group it returns is safe to
// hand to KillGroup. kiro-cli's node engine leads its own group and the stdio MCP servers it spawns
// join that group, so a signal to the wrapper's group never reaches them; the shell commands and
// language servers it starts detached each lead a session of their own.
func GroupsBelow(root int) []Group {
	procs := liveProcs()
	children := make(map[int][]int, len(procs))
	for pid, st := range procs {
		children[st.ppid] = append(children[st.ppid], pid)
	}
	skip := map[int]bool{syscall.Getpgrp(): true}
	if st, ok := procs[root]; ok {
		skip[st.pgrp] = true
	}
	var groups []Group
	seen := map[int]bool{}
	queue := children[root]
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if g := procs[pid].pgrp; g > 1 && !skip[g] && !seen[g] {
			seen[g] = true
			gr := stampGroup(g)
			// From this member's read: the leader's own stat may be gone by now (node reaps a detached leader).
			gr.session = procs[pid].session == g
			groups = append(groups, gr)
		}
		queue = append(queue, children[pid]...)
	}
	return groups
}

// errGroupRefused is KillGroup declining a group it must not or need not signal.
var errGroupRefused = errors.New("procgroup: refusing to signal group")

// KillGroup signals every member of g, a group the caller does not lead (GroupsBelow's or
// SessionLed's result); when g's id is also its session's, every group of that session
// (KillSession, best effort), which reaches a member that moved group after the stamp. It refuses
// ids at or below 1, the caller's own group or session, a g with no live member, and a Stale g.
func KillGroup(g Group, sig syscall.Signal) error {
	if g.ID <= 1 || g.ID == syscall.Getpgrp() {
		return fmt.Errorf("%w %d: init's or the caller's own", errGroupRefused, g.ID)
	}
	if g.Live() == 0 {
		return fmt.Errorf("%w %d: no live member", errGroupRefused, g.ID)
	}
	if g.Stale() {
		return fmt.Errorf("%w %d: the id now names a later group", errGroupRefused, g.ID)
	}
	if g.session {
		return KillSession(g.ID, sig)
	}
	return syscall.Kill(-g.ID, sig)
}

// liveProcs reads every non-zombie process's stat fields, keyed by pid. A /proc it cannot list
// reads as no process, and a pid whose stat it cannot read is left out.
func liveProcs() map[int]procStat {
	out := map[int]procStat{}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return out
	}
	for _, e := range entries {
		pid, cerr := strconv.Atoi(e.Name())
		if cerr != nil {
			continue
		}
		if st, ok := readStat(pid); ok && st.state != 'Z' {
			out[pid] = st
		}
	}
	return out
}

// procStat is the part of /proc/<pid>/stat this package reads.
type procStat struct {
	start               uint64
	ppid, pgrp, session int
	state               byte
}

// statStartIndex is starttime's index after the last ')': stat field 22, counted from field 3.
const statStartIndex = 22 - 3

// readStat reads pid's state letter, parent, process group, session and start time out of
// /proc/<pid>/stat. Fields are counted from the LAST ')' because field 2 is the executable name in
// parens and may itself contain spaces and parens; after that bracket the fields are state, ppid,
// pgrp, session.
func readStat(pid int) (procStat, bool) {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		// The process exited between the directory read and this one, which is
		// the commonest outcome during a teardown sweep.
		return procStat{}, false
	}
	_, rest, found := bytes.CutLast(raw, []byte(")"))
	if !found {
		return procStat{}, false
	}
	f := strings.Fields(string(rest))
	if len(f) <= statStartIndex || f[0] == "" {
		return procStat{}, false
	}
	ppid, perr := strconv.Atoi(f[1])
	pgrp, gerr := strconv.Atoi(f[2])
	session, sidErr := strconv.Atoi(f[3])
	start, serr := strconv.ParseUint(f[statStartIndex], 10, 64)
	if perr != nil || gerr != nil || sidErr != nil || serr != nil {
		return procStat{}, false
	}
	return procStat{start: start, ppid: ppid, pgrp: pgrp, session: session, state: f[0][0]}, true
}

// owns reports whether pid leads id, a group or session, i.e. whether Setpgid or Setsid took
// and id holds only this command's tree. Pure so the guard that keeps a signal off marotte's
// own group can be tested without signalling a non-leader, which would hit the test binary.
func owns(pid, id int) bool { return id == pid }

// AlreadyGone reports whether err says the signal target had already been reaped,
// which for a kill is success under another name. Two spellings, one condition: a
// raw syscall reports ESRCH, (*os.Process).Signal translates it to
// os.ErrProcessDone. EPERM and EINVAL are excluded — real failures a caller must
// still report.
func AlreadyGone(err error) bool {
	return errors.Is(err, syscall.ESRCH) || errors.Is(err, os.ErrProcessDone)
}
