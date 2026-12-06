package kirosession

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// runClaimRenewEvery is how often a held claim's mtime is renewed, well inside KAS's 30 s claimTTL.
	runClaimRenewEvery = 5 * time.Second
	// runClaimBudget is the longest gap between renewals: past it KAS may already have judged the claim stale.
	runClaimBudget = 20 * time.Second
	// runClaimMaxHold bounds one removal's or trim's hold, so a slow scan cannot keep a run from KAS for long.
	runClaimMaxHold = 2 * time.Minute
)

// claimNow is the monotonic clock a held claim is timed on; a test advances it.
var claimNow = time.Now

// heldClaim is a location's run.claim for one removal: marotte's stage published at a vacant name (own), or a
// stale marker another client left (stale). It is never removed, renamed or replaced: it leaves with the run dir,
// or it lapses after KAS's TTL.
type heldClaim struct {
	taken, renewed time.Time
	wf             *dirHandle
	// staged is the published stage's descriptor, kept so a renewal touches only marotte's inode; nil when stale.
	staged *Staged
	claim  claimRecord
}

// takeClaim claims wf, the run dir in h, for the entry: a marker already there is judged on one descriptor's
// fstat, stale by mtime alone as KAS's claimMarker judges it, and recorded; a vacant name gets a journaled stage
// in the trash root on wf's mount, linked at run.claim. A marker that is not stale or cannot be judged answers
// ErrRunOwned, and so does every marker while a same-boot wall jump's quarantine is open, since the wall that
// dated it may have jumped forward.
func (r *Reaper) takeClaim(entry string, h locHandle, wf *dirHandle) (*heldClaim, error) {
	now := claimNow()
	c := &heldClaim{taken: now, renewed: now, wf: wf}
	st, err := statOpened(wf, runClaimName)
	switch {
	case err == nil && !markerStale(&st, time.Now()):
		return nil, fmt.Errorf("%w: a live run.claim", ErrRunOwned)
	case err == nil && r.ledger.JumpOpen():
		return nil, fmt.Errorf("%w: run.claim cannot be judged while the system clock's jump is quarantined", ErrRunOwned)
	case err == nil:
		id := statID(&st)
		c.claim = claimRecord{Kind: claimStale, Dev: id.Dev, Ino: id.Ino, MtimeNs: st.Mtim.Nano()}
		return c, nil
	case errors.Is(err, errSymlink):
		return nil, fmt.Errorf("%w: run.claim is a symlink", ErrRunOwned)
	case !errors.Is(err, unix.ENOENT):
		return nil, fmt.Errorf("%w: its run.claim cannot be read: %w", ErrRunOwned, err)
	}
	if err := r.publishClaim(entry, h.base, c); err != nil {
		return nil, err
	}
	return c, nil
}

// markerStale is KAS's claimMarker rule: a regular file whose mtime is claimTTL or more behind the wall. A
// marker ahead of the wall is fresh, the keep direction.
func markerStale(st *unix.Stat_t, now time.Time) bool {
	return st.Mode&unix.S_IFMT == unix.S_IFREG && now.Sub(time.Unix(0, st.Mtim.Nano())) >= claimTTL
}

// publishClaim appends the stage row, writes the stamp at <entry>.claim-<n> in the trash root and links it at
// run.claim. EEXIST is another client's claim.
func (r *Reaper) publishClaim(entry, base string, c *heldClaim) error {
	stamp, err := claimStamp()
	if err != nil {
		return err
	}
	root := r.roots.Home
	if base != baseHome {
		root = r.roots.Work[base]
	}
	if root == nil {
		return fmt.Errorf("%w: %s is not an authorized root", ErrNotExclusive, base)
	}
	trash, err := trashOf(root)
	if err != nil {
		return err
	}
	defer trash.close()
	n := 1
	if e, ok := r.journal.Entry(entry); ok {
		n = e.NextN()
	}
	sum := sha256.Sum256(stamp)
	name := fmt.Sprintf("%s.claim-%d", entry, n)
	row := &journalRow{E: entry, Op: opStage, N: n, Root: base, Name: name, SHA256: hex.EncodeToString(sum[:])}
	if aerr := r.journal.Append(row); aerr != nil {
		return aerr
	}
	staged, err := stage(trash, name, stamp)
	if err != nil {
		return err
	}
	if err = publishLink(trash, name, c.wf, runClaimName); err != nil {
		staged.close()
		if errors.Is(err, errExists) {
			return fmt.Errorf("%w: another client claimed the run: %w", ErrRunOwned, err)
		}
		return err
	}
	id, err := staged.id()
	if err != nil {
		staged.close()
		return err
	}
	c.staged = staged
	c.claim = claimRecord{Kind: claimOwn, Dev: id.Dev, Ino: id.Ino}
	return nil
}

func claimStamp() ([]byte, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{
		"v": 1, "pid": os.Getpid(), "hostId": hostID(), "owner": "marotte", "leaseToken": hex.EncodeToString(raw[:]),
	})
}

// ensure keeps the claim inside its budget: under runClaimRenewEvery since the last renewal it proceeds; up to
// runClaimBudget it renews an own claim (or re-reads a stale marker); past the budget, past runClaimMaxHold since
// the take, or on any failure the claim is lost and the answer is ErrRunOwned.
func (c *heldClaim) ensure() error {
	now := claimNow()
	since := now.Sub(c.renewed)
	switch {
	case now.Sub(c.taken) >= runClaimMaxHold:
		return fmt.Errorf("%w: the claim was held past its longest hold", ErrRunOwned)
	case since < runClaimRenewEvery:
		return nil
	case since >= runClaimBudget:
		return fmt.Errorf("%w: the claim outlasted its renewal budget", ErrRunOwned)
	}
	var err error
	if c.staged != nil {
		err = c.staged.renew(c.wf, runClaimName)
	} else {
		err = c.holds()
	}
	if err != nil {
		return fmt.Errorf("%w: the claim was lost: %w", ErrRunOwned, err)
	}
	c.renewed = now
	return nil
}

// holds answers nil while run.claim is still exactly the claim taken: the stage's inode, or the stale marker's
// inode and mtime.
func (c *heldClaim) holds() error {
	if c.staged != nil {
		return c.staged.holds(c.wf, runClaimName)
	}
	st, err := statAt(c.wf, runClaimName)
	if err != nil {
		return err
	}
	if statID(&st) != (fileID{Dev: c.claim.Dev, Ino: c.claim.Ino}) || st.Mtim.Nano() != c.claim.MtimeNs {
		return fmt.Errorf("%w: %s", errLost, c.wf.join(runClaimName))
	}
	return nil
}

func (c *heldClaim) close() {
	if c.staged != nil {
		c.staged.close()
	}
	c.wf.close()
}

func ensureAll(claims []*heldClaim) error {
	for _, c := range claims {
		if err := c.ensure(); err != nil {
			return err
		}
	}
	return nil
}

func closeClaims(claims []*heldClaim) {
	for _, c := range claims {
		c.close()
	}
}
