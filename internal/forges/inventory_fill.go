package forges

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
)

// It is a launch value: a cycle that leaves rows unfilled logs how many, and that count is what
// moves it.
const fillBound = 10

// FieldFill.Reason vocabulary.
const (
	fillFilled      = "filled"
	fillNotOnList   = "not_on_list"
	fillUnread      = "unread"
	fillNotSupplied = "not_supplied"
)

// rowField is one row field a family's ListMyPRs leaves unknown and its ReadPR
// supplies, and how a read's value is laid over the list row.
type rowField struct {
	lay  func(dst, src *PR)
	name string
}

var (
	readChecks       = rowField{name: "checks", lay: func(d, s *PR) { d.Action.Checks = s.Action.Checks }}
	readMergeable    = rowField{name: "mergeable", lay: func(d, s *PR) { d.Action.Mergeable = s.Action.Mergeable }}
	readMergeBlocked = rowField{name: "merge_blocked", lay: func(d, s *PR) { d.Action.MergeBlocked = s.Action.MergeBlocked }}
	readHeadSHA      = rowField{name: "head_sha", lay: func(d, s *PR) { d.HeadSHA = s.HeadSHA }}
	readSourceBranch = rowField{name: "source_branch", lay: func(d, s *PR) { d.SourceBranch = s.SourceBranch }}
	readTargetBranch = rowField{name: "target_branch", lay: func(d, s *PR) { d.TargetBranch = s.TargetBranch }}
	// The fold's partial travels with its counts: past its page bound a read
	// marks the row rather than the list.
	readCheckCounts = rowField{name: "check_counts", lay: func(d, s *PR) {
		a, b := &d.Action, &s.Action
		a.ChecksPassing, a.ChecksFailing, a.ChecksPending = b.ChecksPassing, b.ChecksFailing, b.ChecksPending
		a.ChecksNeutral, a.ChecksCancelled, a.ChecksSkipped = b.ChecksNeutral, b.ChecksCancelled, b.ChecksSkipped
		a.ChecksUnknown, a.ChecksTotal = b.ChecksUnknown, b.ChecksTotal
		d.Partial = s.Partial
	}}
	// GitLab's list rows come from many projects, so only a read of the row's
	// own project says whether it runs a merge train.
	readDirectMerge = rowField{name: "direct_merge", lay: func(d, s *PR) {
		d.Action.DirectMerge, d.Action.DirectMergeRefusal = s.Action.DirectMerge, s.Action.DirectMergeRefusal
	}}
)

// familyFill is what a family's ListMyPRs rows lack under listScope's options:
// the fields a read fills, and the ones not even a read supplies (forgeapi's
// ListMyPRs and ReadPR departures).
type familyFill struct {
	read   []rowField
	absent []string
	// sourceFromRead is a list whose rows name no source repository, which a
	// read does.
	sourceFromRead bool
}

func (ff *familyFill) reads(field rowField) bool {
	return slices.ContainsFunc(ff.read, func(f rowField) bool { return f.name == field.name })
}

// feedsNotice reports whether the notice reads this fill: notify's checks or
// watches' source repository.
func (ff *familyFill) feedsNotice() bool {
	return ff.reads(readChecks) || ff.sourceFromRead
}

// mergeComputing reports whether a merge-state field ff reads answered unknown,
// as GitHub answers mergeability while it computes it in the background. A field
// ff never reads is unknown on every read, so it is not asked.
func (ff *familyFill) mergeComputing(read *PR) bool {
	return ff.reads(readMergeable) && read.Action.Mergeable == forgeapi.SupportUnknown.String() ||
		ff.reads(readMergeBlocked) && read.Action.MergeBlocked == forgeapi.MergeBlockUnknown.String()
}

var familyFills = map[forgeapi.Family]familyFill{
	forgeapi.FamilyGitHub: {
		read: []rowField{readMergeable, readMergeBlocked},
	},
	forgeapi.FamilyGitLab: {
		read:   []rowField{readChecks, readMergeable, readMergeBlocked, readDirectMerge},
		absent: []string{"check_counts"},
	},
	forgeapi.FamilyGitea: {
		read:           []rowField{readChecks, readCheckCounts, readMergeable, readHeadSHA, readSourceBranch, readTargetBranch},
		absent:         []string{"merge_blocked", "auto_merge_armed"},
		sourceFromRead: true,
	},
}

type fillKey struct {
	conn    string
	subject string
}

// rowFill is the last read of one row: what it answered, at which updated_at,
// and when. A failed read clears ok and keeps the last answered read, whose
// source the notice's tracking still reads; asOf is zero until one answered.
type rowFill struct {
	read      PR
	updatedAt int64
	asOf      int64
	ok        bool
}

// due ranks a row's next read, f the zero fill when none is held: a fill whose
// checks were pending or, viewed, whose merge state was still computing, then a
// row with no fill or a failed one, then a row updated since its fill, then a
// settled row, which a re-run (checks) or a moved base branch (mergeability)
// changes without moving updated_at.
func (f *rowFill) due(ff *familyFill, viewing bool, row *PR) int {
	switch {
	case f.ok && (f.read.Action.Checks == checkPending || viewing && ff.mergeComputing(&f.read)):
		return 0
	case !f.ok:
		return 1
	case row.UpdatedAt != f.updatedAt:
		return 2
	}
	return rankReread
}

func (f *rowFill) source() (string, bool) {
	return f.read.SourceRepoID, f.asOf != 0
}

// readRows is the one per-row reader: the view's fill and the notice both read through it, under
// one bound a cycle. Every row passed is due, so a caller passes only the rows its cycle reads.
// Unviewed, it reads only a family whose fill the notice reads.
func (p *PRStatusPoller) readRows(ctx context.Context, r *ConnectionRead, rows []PR, viewing bool) {
	ff, ok := familyFills[r.Family]
	if ok && (viewing || ff.feedsNotice()) && r.ReadPR != nil && len(rows) > 0 {
		p.readDue(ctx, r, &ff, rows, viewing)
	}
}

func (p *PRStatusPoller) heldCheck(conn string, row *PR) string {
	if f, ok := p.fills[fillKeyOf(conn, row)]; ok && f.ok {
		return f.read.Action.Checks
	}
	return checkUnread
}

func (p *PRStatusPoller) layFills(r *ConnectionRead, e *InventoryEntry) {
	ff, ok := familyFills[r.Family]
	if !ok {
		return
	}
	kept := make(map[fillKey]struct{})
	for i := range e.Scopes {
		rows := e.Scopes[i].Rows
		for j := range rows {
			k := fillKeyOf(r.Conn.ID, &rows[j])
			kept[k] = struct{}{}
			f, held := p.fills[k]
			rows[j].Fill = layFill(&ff, &f, held, &rows[j])
		}
	}
	for k := range p.fills {
		if _, ok := kept[k]; !ok && k.conn == r.Conn.ID {
			delete(p.fills, k)
		}
	}
}

func fillKeyOf(conn string, row *PR) fillKey {
	return fillKey{conn: conn, subject: marotte.PRSubject(conn, row.RepoID, row.Number).Key}
}

// refill has the next fill read conn's pull request number in repoID with the
// unfilled rows, ahead of the settled ones: a re-run restarts its checks
// without moving updated_at.
func (p *PRStatusPoller) refill(conn, repoID string, number int) {
	p.refillMu.Lock()
	defer p.refillMu.Unlock()
	p.refills[fillKey{conn: conn, subject: marotte.PRSubject(conn, repoID, number).Key}] = struct{}{}
}

func (p *PRStatusPoller) takeRefills(conn string) {
	p.refillMu.Lock()
	defer p.refillMu.Unlock()
	for k := range p.refills {
		if k.conn == conn {
			delete(p.fills, k)
			delete(p.refills, k)
		}
	}
}

func distinctRows(e *InventoryEntry) []PR {
	type rowKey struct {
		repo   string
		number int
	}
	seen := make(map[rowKey]struct{})
	var out []PR
	for i := range e.Scopes {
		for j := range e.Scopes[i].Rows {
			row := &e.Scopes[i].Rows[j]
			key := rowKey{repo: row.RepoID, number: row.Number}
			if _, dup := seen[key]; !dup {
				seen[key] = struct{}{}
				out = append(out, *row)
			}
		}
	}
	return out
}

// dueRow is a row a cycle may read: its rank, and the cycle it has waited since.
type dueRow struct {
	row   *PR
	key   fillKey
	since uint64
	rank  int
}

func byWait(a, b dueRow) int {
	return cmp.Or(cmp.Compare(a.since, b.since), newerFirst(a.row, b.row))
}

const rankReread = 3

// capDue keeps fillBound of the sorted due rows, the last slot for the longest
// waiting of the rest whatever its rank, so rows that stay pending starve none,
// and answers how many it left unfilled (a deferred re-read is not).
func capDue(due []dueRow) (kept []dueRow, unfilled int) {
	if len(due) <= fillBound {
		return due, 0
	}
	last := fillBound - 1
	oldest := last
	for i := last + 1; i < len(due); i++ {
		if byWait(due[i], due[oldest]) < 0 {
			oldest = i
		}
	}
	due[last], due[oldest] = due[oldest], due[last]
	for _, d := range due[fillBound:] {
		if d.rank < rankReread {
			unfilled++
		}
	}
	return due[:fillBound], unfilled
}

// readDue reads the due rows by rank, each rank by wait, under capDue, and logs
// the cycle's failed reads once.
func (p *PRStatusPoller) readDue(ctx context.Context, r *ConnectionRead, ff *familyFill, rows []PR, viewing bool) {
	due := p.dueRows(r.Conn.ID, ff, rows, viewing)
	slices.SortFunc(due, func(a, b dueRow) int { return cmp.Or(cmp.Compare(a.rank, b.rank), byWait(a, b)) })
	due, left := capDue(due)
	if left > 0 {
		slog.Info("pr fill: the bound left rows unfilled", "forge", r.Conn.ID, "unfilled", left, "bound", fillBound)
	}
	var failed []*PR
	var firstErr error
	for _, d := range due {
		p.waits[d.key] = p.cycle
		got, err := r.ReadPR(ctx, d.row.RepoID, d.row.Number)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			failed = append(failed, d.row)
			f := p.fills[d.key]
			f.ok = false
			p.fills[d.key] = f
			continue
		}
		p.fills[d.key] = rowFill{read: got, updatedAt: got.UpdatedAt, asOf: time.Now().UnixMilli(), ok: true}
	}
	if len(failed) > 0 {
		slog.Debug("pr fill: reading pull requests failed", "forge", r.Conn.ID, "failed", len(failed),
			"repo", logsafe.Field(failed[0].Repo), "number", failed[0].Number, "error", logsafe.Field(firstErr.Error()))
	}
}

// dueRows ranks the rows of conn, each with the cycle it has waited since: its
// last read, or the cycle it fell due unread. A row not among them stops
// waiting.
func (p *PRStatusPoller) dueRows(conn string, ff *familyFill, rows []PR, viewing bool) []dueRow {
	p.takeRefills(conn)
	due := make([]dueRow, 0, len(rows))
	waiting := make(map[fillKey]struct{}, len(rows))
	for i := range rows {
		k := fillKeyOf(conn, &rows[i])
		f := p.fills[k]
		since, queued := p.waits[k]
		if !queued {
			since = p.cycle
			p.waits[k] = since
		}
		waiting[k] = struct{}{}
		due = append(due, dueRow{row: &rows[i], key: k, since: since, rank: f.due(ff, viewing, &rows[i])})
	}
	maps.DeleteFunc(p.waits, func(k fillKey, _ uint64) bool {
		_, ok := waiting[k]
		return k.conn == conn && !ok
	})
	return due
}

// layFill lays a held read over row and answers the row's fill: every field the
// family's list lacks, with why it holds its value.
func layFill(ff *familyFill, f *rowFill, held bool, row *PR) []FieldFill {
	reason, asOf := fillNotOnList, int64(0)
	switch {
	case held && f.ok:
		reason, asOf = fillFilled, f.asOf
	case held:
		reason = fillUnread
	}
	out := make([]FieldFill, 0, len(ff.read)+len(ff.absent))
	for _, field := range ff.read {
		if reason == fillFilled {
			field.lay(row, &f.read)
		}
		out = append(out, FieldFill{Field: field.name, Reason: reason, AsOf: asOf})
	}
	for _, name := range ff.absent {
		out = append(out, FieldFill{Field: name, Reason: fillNotSupplied})
	}
	return out
}

// readQueues reads the merge queue places of e's rows its family's merge
// decides by queue, one read per repository and at most fillBound reads a
// cycle; a failed read keeps the repository's last places.
func (p *PRStatusPoller) readQueues(ctx context.Context, r *ConnectionRead, e *InventoryEntry) {
	if r.ReadQueue == nil {
		return
	}
	order, byRepo := queuedRepos(e)
	for _, k := range order[:min(len(order), fillBound)] {
		places, err := r.ReadQueue(ctx, k.id, k.forgeID, byRepo[k])
		if err != nil {
			slog.Debug("pr fill: reading merge queue places failed", "forge", r.Conn.ID, "error", logsafe.Field(err.Error()))
			continue
		}
		for _, n := range byRepo[k] {
			key := fillKey{conn: r.Conn.ID, subject: marotte.PRSubject(r.Conn.ID, k.id, n).Key}
			if place, ok := places[n]; ok {
				p.queues[key] = place
			} else {
				delete(p.queues, key)
			}
		}
	}
}

type queueRepo struct {
	id      string
	forgeID int64
}

// queuedRepos answers the repositories of e's rows whose merge waits on a
// queue, in row order, and each one's PR numbers.
func queuedRepos(e *InventoryEntry) (order []queueRepo, byRepo map[queueRepo][]int) {
	byRepo = map[queueRepo][]int{}
	rows := distinctRows(e)
	for i := range rows {
		row := &rows[i]
		if row.Action.DirectMergeRefusal != forgeapi.CodeQueueRequired || row.RepoForgeID < 1 {
			continue
		}
		k := queueRepo{id: row.RepoID, forgeID: row.RepoForgeID}
		if _, seen := byRepo[k]; !seen {
			order = append(order, k)
		}
		byRepo[k] = append(byRepo[k], row.Number)
	}
	return order, byRepo
}

// layQueues lays the held places over e's rows and drops those of rows e no
// longer holds.
func (p *PRStatusPoller) layQueues(conn string, e *InventoryEntry) {
	kept := map[fillKey]struct{}{}
	for i := range e.Scopes {
		rows := e.Scopes[i].Rows
		for j := range rows {
			k := fillKeyOf(conn, &rows[j])
			kept[k] = struct{}{}
			if place, ok := p.queues[k]; ok && rows[j].Action.DirectMergeRefusal == forgeapi.CodeQueueRequired {
				rows[j].Queue = &place
			}
		}
	}
	maps.DeleteFunc(p.queues, func(k fillKey, _ QueuePlace) bool {
		_, ok := kept[k]
		return k.conn == conn && !ok
	})
}
