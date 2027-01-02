// Package specapproval records which phase of which spec a person signed off, and against exactly which version of its
// document. It enforces nothing: it keeps the approved version, so the page can say "changed since you approved it".
package specapproval

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/marotte"
)

// Part is the table of the approvals in marotte.db. A step a released version has gone through is never edited.
var Part = sqlitestore.Part{
	Name: "spec_approvals",
	Steps: []sqlitestore.Step{{SQL: `
create table spec_approvals (
  dir   text not null,
  phase text not null,
  hash  text not null,
  at    integer not null,
  user  text not null,
  primary key (dir, phase)
) strict, without rowid;
`}},
}

// maxDirBytes caps one spec's key, a folder below the workspace.
const maxDirBytes = 512

var (
	errBadPhase = errors.New("not an approvable spec phase")
	errBadHash  = errors.New("hash must be a sha256 hex digest")
	errBadDir   = errors.New("bad spec dir")
	// ErrShut means marotte.db is not open, so nothing was recorded.
	ErrShut = errors.New("the spec approvals cannot be saved")
	// ErrUnsure means marotte.db went away during the save, so the approval may show after a restart.
	ErrUnsure = errors.New("whether the spec approval was saved is not known")
)

// sha256Hex matches a lowercase sha256 hex digest, which is what internal/spec hashes a document to.
var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Phases is the closed set a phase may name, derived from marotte.SpecDocRole: every role but other, which can hold
// several documents.
func Phases() []marotte.SpecDocRole {
	return []marotte.SpecDocRole{
		marotte.SpecDocRoleRequirements,
		marotte.SpecDocRoleDesign,
		marotte.SpecDocRoleTasks,
	}
}

// ValidHash reports whether hash is a lowercase sha256 hex digest (internal/spec's hash).
func ValidHash(hash string) bool { return sha256Hex.MatchString(hash) }

// ValidPhase reports whether phase is one of Phases.
func ValidPhase(phase string) bool { return slices.Contains(Phases(), marotte.SpecDocRole(phase)) }

// file is marotte.db as the store has it.
type file interface {
	Read(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
	Save(ctx context.Context, fn func(context.Context, *sqlitestore.Tx) error) error
	Err() error
}

// Store is the approvals in marotte.db.
type Store struct{ file file }

// NewStore answers the approvals in f, which has Part.
func NewStore(f file) *Store { return &Store{file: f} }

// Approve records that a person approved phase of the spec at dir, against hash. Approving it again overwrites. Whether
// hash still is the document's is the caller's to check. An error recorded nothing, but for ErrUnsure.
func (s *Store) Approve(ctx context.Context, dir, phase, hash, user string) error {
	switch {
	case dir == "" || len(dir) > maxDirBytes:
		return fmt.Errorf("%w: %q", errBadDir, dir)
	case !ValidPhase(phase):
		return fmt.Errorf("%w: %q", errBadPhase, phase)
	case !ValidHash(hash):
		return fmt.Errorf("%w: %q", errBadHash, hash)
	}
	if err := s.file.Err(); err != nil {
		return fmt.Errorf("%w: %w", ErrShut, err)
	}
	err := s.file.Save(ctx, func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `
insert into spec_approvals(dir, phase, hash, at, user) values(?, ?, ?, ?, ?)
on conflict(dir, phase) do update set hash = excluded.hash, at = excluded.at, user = excluded.user`,
			dir, phase, hash, time.Now().UnixMilli(), user)
		return err
	})
	if err != nil && s.file.Err() != nil {
		return fmt.Errorf("%w: %w", ErrUnsure, err)
	}
	return err
}

// For answers the approvals of one spec by phase, with Stale unset (pass them to Derive), nil when it has none.
func (s *Store) For(ctx context.Context, dir string) (map[string]marotte.SpecApproval, error) {
	type row struct {
		phase string
		a     marotte.SpecApproval
	}
	var rows []row
	err := s.file.Read(ctx, func(ctx context.Context, tx *sqlitestore.Tx) (err error) {
		rows, err = sqlitestore.All(ctx, tx, func(rs *sql.Rows) (r row, err error) {
			var at int64
			err = rs.Scan(&r.phase, &r.a.Hash, &at, &r.a.User)
			r.a.At = time.UnixMilli(at).UTC()
			return r, err
		}, `select phase, hash, at, user from spec_approvals where dir = ?`, dir)
		return err
	})
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	out := make(map[string]marotte.SpecApproval, len(rows))
	for _, r := range rows {
		out[r.phase] = r.a
	}
	return out, nil
}

// Derive fills Stale by comparing each approved hash with the phase's document now. A document that is gone is stale,
// not left out, and so is one over the cap, whose hash is empty. For a shared role the first document in display order
// decides, the one the reader approved.
func Derive(approvals map[string]marotte.SpecApproval, docs []marotte.SpecDoc) map[string]marotte.SpecApproval {
	if len(approvals) == 0 {
		return nil
	}
	live := make(map[string]string, len(docs))
	for _, d := range docs {
		role := string(d.Role)
		if _, seen := live[role]; !seen {
			live[role] = d.Hash
		}
	}
	out := make(map[string]marotte.SpecApproval, len(approvals))
	for phase, a := range approvals {
		a.Stale = live[phase] == "" || live[phase] != a.Hash
		out[phase] = a
	}
	return out
}
