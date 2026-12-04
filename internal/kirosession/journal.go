package kirosession

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/ids"
)

// The journal is marotte's one durable record of what it detached and what cleanup it still owes. Recovery reads
// nothing else: a name in KAS's store or a trash root is acted on only when a row here names it with its inode, so
// a checkout or a restore carrying look-alike names is never touched.

const (
	journalVersion = 1
	// journalReadLimit bounds the one whole read at open; compaction keeps the file near journalCompactSize.
	journalReadLimit   = 64 << 20
	journalCompactSize = 1 << 20
	// runRemovedTTL is how long a removed run's fact answers after its removal closed, on the recorded clock.
	runRemovedTTL  = 24 * time.Hour
	entryRandBytes = 4
)

// Journal ops, kinds and object types as written on disk.
const (
	opBegin    = "begin"
	opStage    = "stage"
	opIntent   = "intent"
	opMoved    = "moved"
	opBack     = "back"
	opHeld     = "held"
	opFinal    = "final"
	opOwed     = "owed"
	opFreeing  = "freeing"
	opFreed    = "freed"
	opResolved = "resolved"
	opTeardown = "teardown"
	opDone     = "done"
	opAbandon  = "abandon"
	opStamp    = "stamp"

	kindRun    = "run"
	kindTrim   = "trim"
	kindFolder = "folder"
	kindLog    = "log"

	objRun     = "run"
	objStep    = "step"
	objSidecar = "sidecar"
	objFolder  = "folder"
	objLog     = "log"

	locBucket = "bucket"
	locWork   = "work"

	claimOwn   = "own"
	claimStale = "stale"

	partLog   = "log"
	partLease = "lease"

	baseHome   = "home"
	baseConfig = "config"

	storeDirName = "sessions"
	runsDirName  = "runs"
)

// ErrJournalUnread is every destructive entry point's refusal while the journal cannot be opened, read or trusted.
var ErrJournalUnread = errors.New("the removal record cannot be read")

// errBadRow marks a row the validator refuses; the line's whole entry is left owed.
var errBadRow = errors.New("invalid removal record line")

// R is an instant on the recorded clock (section 2 of the design), in nanoseconds.
type R int64

// FileID is a file's identity.
type FileID struct {
	Dev uint64 `json:"dev"`
	Ino uint64 `json:"ino"`
}

// Claim is a location's run.claim as the decision saw it: marotte's published stage (own) or a stale marker.
type Claim struct {
	Kind    string `json:"kind"`
	Dev     uint64 `json:"dev"`
	Ino     uint64 `json:"ino"`
	MtimeNs int64  `json:"mtime_ns,omitempty"`
}

// Location is one wf_X directory of a run: in a bucket's workflows, or in a configured work dir's .kiro/workflows.
type Location struct {
	Loc    string `json:"loc"`
	Bucket string `json:"bucket,omitempty"`
	Work   string `json:"work,omitempty"`
	Exec   Exec   `json:"exec"`
	Claim  Claim  `json:"claim"`
	Dir    FileID `json:"dir"`
	Run    FileID `json:"run"`
	End    R      `json:"end"`
}

// StepRef is one step session of a run entry and the indexes of the locations that name it.
type StepRef struct {
	ID   string `json:"id"`
	Locs []int  `json:"locs"`
}

// Src is where an object was: a directory named from its base root, that directory's identity and the name.
// Base is "home" (KIRO_HOME), "config" or a configured work dir's absolute path.
type Src struct {
	Base string `json:"base"`
	Dir  string `json:"dir"`
	Name string `json:"name"`
	ID   FileID `json:"id"`
}

// Row is one journal line. Which fields an op carries is checked by validRow.
type Row struct {
	Src            *Src            `json:"src,omitempty"`
	Loc            *int            `json:"loc,omitempty"`
	LeaseStartedAt *time.Time      `json:"lease_started_at,omitempty"`
	Bucket         string          `json:"bucket,omitempty"`
	WorkflowID     string          `json:"workflow_id,omitempty"`
	SessionID      string          `json:"session_id,omitempty"`
	Part           string          `json:"part,omitempty"`
	Why            string          `json:"why,omitempty"`
	Kind           string          `json:"kind,omitempty"`
	ID             string          `json:"id,omitempty"`
	Op             string          `json:"op"`
	E              string          `json:"e"`
	Root           string          `json:"root,omitempty"`
	Name           string          `json:"name,omitempty"`
	SHA256         string          `json:"sha256,omitempty"`
	Obj            string          `json:"obj,omitempty"`
	Log            *FileID         `json:"log,omitempty"`
	Steps          []StepRef       `json:"steps,omitempty"`
	Sidecars       []Sidecar       `json:"sidecars,omitempty"`
	IDs            []string        `json:"ids,omitempty"`
	Locations      []Location      `json:"locations,omitempty"`
	R              json.RawMessage `json:"r,omitempty"`
	N              int             `json:"n,omitempty"`
	Dev            uint64          `json:"dev,omitempty"`
	Ino            uint64          `json:"ino,omitempty"`
	Size           int64           `json:"size,omitempty"`
	MtimeNs        int64           `json:"mtime_ns,omitempty"`
	BtimeNs        int64           `json:"btime_ns,omitempty"`
	V              int             `json:"v"`
}

// Sidecar is one sessions/cli file of a step, recorded in the step's intent before the folder moves: recovery
// replays exactly this set, so a file that appears or is replaced later never enters the removal.
type Sidecar struct {
	Name    string `json:"name"`
	Dev     uint64 `json:"dev"`
	Ino     uint64 `json:"ino"`
	Size    int64  `json:"size"`
	MtimeNs int64  `json:"mtime_ns"`
	BtimeNs int64  `json:"btime_ns"`
}

func (c *Sidecar) stamp() FileStamp {
	return FileStamp{Dev: c.Dev, Ino: c.Ino, Size: c.Size, MtimeNs: c.MtimeNs, BtimeNs: c.BtimeNs}
}

// Object is one recorded object of an entry: its intent and the op of the last row naming it. Decided is set
// once a row commits the object's removal (moved, final or freeing; a trim folder's moved commits nothing).
type Object struct {
	Phase   string
	Why     string
	Intent  Row
	Decided bool
}

// Entry is one removal as the journal records it.
type Entry struct {
	Teardown map[string]bool
	Stages   map[int]Row
	Objects  map[int]*Object
	Name     string
	// Closed is "done" or "abandon" once written.
	Closed string
	Order  []int
	Owed   []string
	lines  [][]byte
	Begin  Row
	r      R
	// Stamped is set once the entry's stamp row is durable.
	Stamped bool
	// Bad is set when a line of the entry failed validation: the entry is never worked, and compaction keeps it.
	Bad   bool
	dated bool
}

// NextN answers an object index no row of the entry has used, so every n names one object for the entry's
// lifetime (compaction keeps an open entry whole).
func (e *Entry) NextN() int {
	n := 0
	for k := range e.Objects {
		n = max(n, k)
	}
	for k := range e.Stages {
		n = max(n, k)
	}
	return n + 1
}

// aged reports whether a closed entry is at least ttl old: R_now − r, with r its latest non-null r. An entry
// with no dated r, or with no computable R_now, never ages, and a negative difference is age 0.
func (e *Entry) aged(now R, nowOK bool, ttl time.Duration) bool {
	if e.Closed == "" || !e.dated || !nowOK {
		return false
	}
	return time.Duration(now-e.r) >= ttl
}

// RemovedFact is the record that one location of a run was removed: the location and its execution.
type RemovedFact struct {
	WorkflowID string
	Entry      string
	Loc        Location
}

// facts answers the removed facts of a run entry: each run object decided at its trash name.
func (e *Entry) facts() []RemovedFact {
	if e.Bad || e.Begin.Kind != kindRun {
		return nil
	}
	var out []RemovedFact
	for _, n := range e.Order {
		o := e.Objects[n]
		if o.Intent.Obj != objRun || !decided(o.Phase) {
			continue
		}
		out = append(out, RemovedFact{WorkflowID: e.Begin.WorkflowID, Entry: e.Name, Loc: e.Begin.Locations[*o.Intent.Loc]})
	}
	return out
}

// trimFolder reports whether o is a trim's step folder, which only a final row commits.
func (e *Entry) trimFolder(o *Object) bool {
	return e.Begin.Kind == kindTrim && o.Intent.Obj == objStep
}

func decided(phase string) bool {
	return phase == opMoved || phase == opFinal || phase == opFreeing || phase == opFreed
}

type journalLine struct {
	entry string
	raw   []byte
}

// Journal is the open removal record. Every method runs under the caller's Reaper.removeMu.
type Journal struct {
	broken  error
	dir     *Dir
	app     Appender
	entries map[string]*Entry
	work    []string
	lines   []journalLine
	order   []string
	size    int
}

// reopenAppend is the compaction's reopen, a seam so a test can fail it or hand back another file.
var reopenAppend = openAppendPrivate

// OpenJournal opens and reads the journal in the opened config root, creating it when absent. work lists the
// configured legacy work dirs a row may name. A torn last line (a crash mid-append) is cut before the journal
// answers, so no fragment ever becomes an interior line.
func OpenJournal(config *Dir, work []string) (*Journal, error) {
	app, err := openAppendPrivate(config, journalName, true)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrJournalUnread, err)
	}
	j := &Journal{dir: config, app: app, work: slices.Clone(work)}
	b, err := readSmall(config, journalName, journalReadLimit)
	if err != nil {
		app.close()
		return nil, fmt.Errorf("%w: %w", ErrJournalUnread, err)
	}
	complete, torn := cutTorn(b)
	if err := j.load(complete); err != nil {
		app.close()
		return nil, err
	}
	if torn {
		if err := j.rewrite(complete); err != nil {
			j.Close()
			return nil, fmt.Errorf("%w: %w", ErrJournalUnread, err)
		}
	}
	return j, nil
}

// cutTorn answers b up to and including its last newline, and whether anything followed it.
func cutTorn(b []byte) ([]byte, bool) {
	i := bytes.LastIndexByte(b, '\n')
	return b[:i+1], i+1 < len(b)
}

func (j *Journal) load(b []byte) error {
	j.entries = map[string]*Entry{}
	j.order = nil
	j.lines = nil
	j.size = len(b)
	for i, raw := range bytes.SplitAfter(b, []byte("\n")) {
		if len(raw) == 0 {
			continue
		}
		raw = bytes.Clone(raw)
		line := bytes.TrimSuffix(raw, []byte("\n"))
		if len(bytes.TrimSpace(line)) == 0 {
			// The blank line an append after a torn tail once began with.
			j.lines = append(j.lines, journalLine{raw: raw})
			continue
		}
		var head struct {
			E string `json:"e"`
		}
		if json.Unmarshal(line, &head) != nil {
			return fmt.Errorf("%w: line %d is not a record of any removal", ErrJournalUnread, i+1)
		}
		if _, ok := entryID(head.E); !ok {
			return fmt.Errorf("%w: line %d names no valid removal", ErrJournalUnread, i+1)
		}
		e := j.entry(head.E)
		e.lines = append(e.lines, raw)
		j.lines = append(j.lines, journalLine{raw: raw, entry: head.E})
		if e.Bad {
			continue
		}
		row, err := decodeRow(line)
		if err == nil {
			err = j.apply(e, &row)
		}
		if err != nil {
			e.Bad = true
		}
	}
	return nil
}

func (j *Journal) entry(name string) *Entry {
	e, ok := j.entries[name]
	if !ok {
		e = &Entry{Name: name, Stages: map[int]Row{}, Objects: map[int]*Object{}, Teardown: map[string]bool{}}
		j.entries[name] = e
		j.order = append(j.order, name)
	}
	return e
}

func decodeRow(line []byte) (Row, error) {
	var row Row
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&row); err != nil {
		return Row{}, fmt.Errorf("%w: %w", errBadRow, err)
	}
	if dec.More() {
		return Row{}, fmt.Errorf("%w: trailing data", errBadRow)
	}
	return row, nil
}

// apply checks row against e's recorded state and, when it is valid, records it.
func (j *Journal) apply(e *Entry, row *Row) error {
	if err := j.validRow(e, row); err != nil {
		return err
	}
	switch row.Op {
	case opBegin:
		e.Begin = *row
	case opStage:
		e.Stages[row.N] = *row
	case opIntent:
		e.Objects[row.N] = &Object{Intent: *row, Phase: opIntent}
		e.Order = append(e.Order, row.N)
	case opMoved, opBack, opFinal, opFreeing, opFreed, opResolved:
		o := e.Objects[row.N]
		o.Phase = row.Op
		o.Decided = o.Decided || row.Op == opFinal || row.Op == opFreeing || (row.Op == opMoved && !e.trimFolder(o))
	case opHeld:
		e.Objects[row.N].Phase = row.Op
		e.Objects[row.N].Why = row.Why
	case opOwed:
		e.Owed = row.IDs
	case opTeardown:
		e.Teardown[row.Part] = true
	case opDone, opAbandon:
		e.Closed = row.Op
		e.date(row.R)
	case opStamp:
		e.Stamped = true
		e.date(row.R)
	}
	return nil
}

func (e *Entry) date(raw json.RawMessage) {
	if r, ok := rValue(raw); ok {
		e.r, e.dated = r, true
	}
}

// rValue answers a non-null r; validRow has already refused anything but null or an integer.
func rValue(raw json.RawMessage) (R, bool) {
	n, err := strconv.ParseInt(string(raw), 10, 64)
	return R(n), err == nil
}

func bad(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errBadRow, fmt.Sprintf(format, args...))
}

// validRow is the one check of a row, read from disk or about to be appended.
func (j *Journal) validRow(e *Entry, row *Row) error {
	if err := validHead(e, row); err != nil {
		return err
	}
	switch row.Op {
	case opBegin:
		return j.validBegin(e, row)
	case opStage:
		return j.validStage(e, row)
	case opIntent:
		return j.validIntent(e, row)
	case opMoved, opBack, opFinal, opFreeing, opFreed, opResolved, opHeld:
		return validPhase(e, row)
	case opOwed:
		return validOwed(row.IDs)
	case opTeardown:
		if row.Part != partLog && row.Part != partLease {
			return bad("teardown part %q", row.Part)
		}
		return nil
	case opDone, opAbandon:
		return validClose(e, row)
	case opStamp:
		if e.Closed == "" || e.Stamped {
			return bad("stamp without its close, or twice")
		}
		return validR(row.R, false)
	}
	return bad("op %q", row.Op)
}

func validHead(e *Entry, row *Row) error {
	switch {
	case row.V != journalVersion:
		return bad("version %d", row.V)
	case row.E != e.Name:
		return bad("entry %q", row.E)
	case row.Op != opBegin && row.Op != opStage && row.Op != opAbandon && e.Begin.Op == "":
		return bad("%s before begin", row.Op)
	case e.Closed != "" && row.Op != opStamp:
		return bad("%s after %s", row.Op, e.Closed)
	}
	return nil
}

func validPhase(e *Entry, row *Row) error {
	if e.Objects[row.N] == nil {
		return bad("%s of unrecorded object %d", row.Op, row.N)
	}
	if row.Op == opHeld && row.Why == "" {
		return bad("held without a reason")
	}
	return nil
}

func validOwed(steps []string) error {
	for _, id := range steps {
		if !validSessionID(id) {
			return bad("owed step %q", id)
		}
	}
	return nil
}

// validClose refuses a close while an object is held: compaction drops closed entries, and a held object's
// identity and names must outlive it until a resolved row.
func validClose(e *Entry, row *Row) error {
	for _, o := range e.Objects {
		if o.Phase == opHeld {
			return bad("%s while object %d is held", row.Op, o.Intent.N)
		}
	}
	return validR(row.R, true)
}

func validR(raw json.RawMessage, nullOK bool) error {
	if nullOK && string(raw) == "null" {
		return nil
	}
	if _, err := strconv.ParseInt(string(raw), 10, 64); err != nil {
		return bad("r %q", raw)
	}
	return nil
}

func (j *Journal) validBegin(e *Entry, row *Row) error {
	if e.Begin.Op != "" {
		return bad("second begin")
	}
	if err := validSubject(row); err != nil {
		return err
	}
	if row.Log != nil && row.Kind != kindRun {
		return bad("log identity on a %s entry", row.Kind)
	}
	for i := range row.Locations {
		if err := j.validLocation(&row.Locations[i]); err != nil {
			return err
		}
	}
	return validSteps(row.Steps, len(row.Locations))
}

// validSubject checks that the entry name's id is the row's workflow or session id, by kind.
func validSubject(row *Row) error {
	id, _ := entryID(row.E)
	switch row.Kind {
	case kindRun, kindLog:
		if !runEntryID(id) || row.WorkflowID != id || row.SessionID != "" {
			return bad("workflow %q of entry %q", row.WorkflowID, row.E)
		}
	case kindTrim:
		if !runEntryID(id) || row.WorkflowID != id || row.SessionID != "" || validName(row.Bucket) != nil {
			return bad("trim %q of entry %q in bucket %q", row.WorkflowID, row.E, row.Bucket)
		}
	case kindFolder:
		if row.SessionID != id || row.WorkflowID != "" {
			return bad("session %q of entry %q", row.SessionID, row.E)
		}
	default:
		return bad("kind %q", row.Kind)
	}
	return nil
}

func validSteps(steps []StepRef, locations int) error {
	for _, s := range steps {
		if !validSessionID(s.ID) {
			return bad("step %q", s.ID)
		}
		for _, i := range s.Locs {
			if i < 0 || i >= locations {
				return bad("step %q location %d", s.ID, i)
			}
		}
	}
	return nil
}

func (j *Journal) validLocation(l *Location) error {
	switch {
	case l.Loc == locBucket && validName(l.Bucket) == nil && l.Work == "":
	case l.Loc == locWork && l.Bucket == "" && slices.Contains(j.work, l.Work):
	default:
		return bad("location %q %q %q", l.Loc, l.Bucket, l.Work)
	}
	if l.Claim.Kind != claimOwn && l.Claim.Kind != claimStale {
		return bad("location claim %q", l.Claim.Kind)
	}
	return nil
}

func (j *Journal) validStage(e *Entry, row *Row) error {
	if err := freshN(e, row.N); err != nil {
		return err
	}
	if row.Root != baseHome && !slices.Contains(j.work, row.Root) {
		return bad("stage root %q", row.Root)
	}
	if validName(row.Name) != nil || !validHash(row.SHA256) {
		return bad("stage %q %q", row.Name, row.SHA256)
	}
	return nil
}

func validHash(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32
}

func freshN(e *Entry, n int) error {
	if n < 1 {
		return bad("n %d", n)
	}
	if _, ok := e.Stages[n]; ok || e.Objects[n] != nil {
		return bad("n %d used twice", n)
	}
	return nil
}

func (j *Journal) validIntent(e *Entry, row *Row) error {
	if err := freshN(e, row.N); err != nil {
		return err
	}
	if row.Src == nil || validName(row.Src.Name) != nil || !j.validSrcDir(row.Obj, row.Src) {
		return bad("intent %d source", row.N)
	}
	if row.Root != row.Src.Base {
		return bad("intent %d root %q is not its source's", row.N, row.Root)
	}
	if len(row.Sidecars) > 0 && row.Obj != objStep && row.Obj != objFolder {
		return bad("sidecars on a %s intent", row.Obj)
	}
	return validObject(e, row)
}

// validObject checks the fields an intent carries for its object kind.
func validObject(e *Entry, row *Row) error {
	switch row.Obj {
	case objRun:
		if e.Begin.Kind != kindRun || row.Loc == nil || *row.Loc < 0 || *row.Loc >= len(e.Begin.Locations) {
			return bad("run intent %d location", row.N)
		}
	case objStep:
		if !validSessionID(row.ID) || row.ID != row.Src.Name {
			return bad("step intent %d id %q", row.N, row.ID)
		}
		return validSidecars(row, row.ID)
	case objSidecar:
		return validSidecarIntent(e, row)
	case objFolder:
		if e.Begin.Kind != kindFolder {
			return bad("folder intent %d in a %s entry", row.N, e.Begin.Kind)
		}
		return validSidecars(row, e.Begin.SessionID)
	case objLog:
	default:
		return bad("object %q", row.Obj)
	}
	return nil
}

// validSidecarIntent checks a sidecar's owner: a folder entry's files are its own session's, a v2 stem included; a
// run's are a step's.
func validSidecarIntent(e *Entry, row *Row) error {
	owner := validSessionID(row.ID)
	if e.Begin.Kind == kindFolder {
		owner = row.ID == e.Begin.SessionID
	}
	if !owner || !sidecarOf(row.ID, row.Src.Name) {
		return bad("sidecar intent %d of session %q", row.N, row.ID)
	}
	return nil
}

// validSidecars checks that every sidecar a step or folder intent records is one of session id's files.
func validSidecars(row *Row, id string) error {
	for _, c := range row.Sidecars {
		if !sidecarOf(id, c.Name) {
			return bad("%s intent %d sidecar %q", row.Obj, row.N, c.Name)
		}
	}
	return nil
}

// sidecarOf reports whether name is one of step's sessions/cli files: the step id, a dot, then a suffix.
func sidecarOf(step, name string) bool {
	suffix, ok := strings.CutPrefix(name, step+".")
	return ok && suffix != "" && validName(name) == nil
}

// validSrcDir reports whether src names a directory the object's kind is moved from: a bucket's workflows or a
// work dir's .kiro/workflows (run), a bucket (step, folder), sessions/cli (sidecar), the config root's runs (log).
func (j *Journal) validSrcDir(obj string, src *Src) bool {
	parts := strings.Split(src.Dir, "/")
	if slices.ContainsFunc(parts, func(p string) bool { return validName(p) != nil }) {
		return false
	}
	home := src.Base == baseHome
	switch obj {
	case objRun:
		if home {
			return len(parts) == 3 && parts[0] == storeDirName && parts[2] == workflowsDirName
		}
		return slices.Contains(j.work, src.Base) && src.Dir == ".kiro/"+workflowsDirName
	case objStep, objFolder:
		return home && len(parts) == 2 && parts[0] == storeDirName && parts[1] != cliDirName
	case objSidecar:
		return home && src.Dir == storeDirName+"/"+cliDirName
	case objLog:
		return src.Base == baseConfig && src.Dir == runsDirName
	}
	return false
}

// entryID answers the workflow or session id an entry name starts with: <id>-<unix nanos>-<8 hex>.
func entryID(name string) (string, bool) {
	rest, suffix, ok := strings.CutLast(name, "-")
	if !ok || len(suffix) != 2*entryRandBytes || !isLowerHex(suffix) {
		return "", false
	}
	id, nanos, ok := strings.CutLast(rest, "-")
	if !ok || nanos == "" || strings.Trim(nanos, "0123456789") != "" {
		return "", false
	}
	// ids.ValidSessionID admits a dead v2-engine file's stem, which names a folder entry of cli files.
	if runEntryID(id) || validSessionID(id) || ids.ValidSessionID(id) {
		return id, true
	}
	return "", false
}

// runEntryID reports whether id is a workflow id, the subject of a run, trim or log entry.
func runEntryID(id string) bool {
	return strings.HasPrefix(id, "wf_") && ids.ValidChatID(id)
}

func isLowerHex(s string) bool {
	return strings.Trim(s, "0123456789abcdef") == ""
}

// NewEntryName answers a fresh entry name for a workflow or session id.
func NewEntryName(id string) (string, error) {
	b := make([]byte, entryRandBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	name := id + "-" + strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + hex.EncodeToString(b)
	if _, ok := entryID(name); !ok {
		return "", fmt.Errorf("%w: %q", ErrBadName, id)
	}
	return name, nil
}

// Append makes row durable, then records it. A row the validator refuses writes nothing. A failed write or
// sync leaves the row's durability unknown, so the journal closes and every later call answers ErrJournalUnread
// until the next OpenJournal re-reads the disk: nothing the row was to allow may run.
func (j *Journal) Append(row *Row) error {
	if j.broken != nil {
		return j.broken
	}
	row.V = journalVersion
	e, known := j.entries[row.E]
	if !known {
		if _, ok := entryID(row.E); !ok || row.Op != opBegin && row.Op != opStage {
			return bad("%s of unknown entry %q", row.Op, row.E)
		}
		e = &Entry{Name: row.E, Stages: map[int]Row{}, Objects: map[int]*Object{}, Teardown: map[string]bool{}}
	}
	if e.Bad {
		return bad("entry %q is unreadable", row.E)
	}
	if err := j.validRow(e, row); err != nil {
		return err
	}
	line, err := json.Marshal(row)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if err := appendSync(j.app, line); err != nil {
		j.fail(err)
		return j.broken
	}
	if !known {
		j.entries[row.E] = e
		j.order = append(j.order, row.E)
	}
	e.lines = append(e.lines, line)
	j.lines = append(j.lines, journalLine{raw: line, entry: row.E})
	j.size += len(line)
	return j.apply(e, row)
}

func (j *Journal) fail(err error) {
	j.broken = fmt.Errorf("%w: %w", ErrJournalUnread, err)
	j.app.close()
}

// Err answers ErrJournalUnread once the journal has closed, nil while it can be used.
func (j *Journal) Err() error { return j.broken }

// Close releases the append descriptor.
func (j *Journal) Close() {
	if j.broken == nil {
		j.app.close()
		j.broken = fmt.Errorf("%w: closed", ErrJournalUnread)
	}
}

// Entries answers every entry in file order.
func (j *Journal) Entries() []*Entry {
	out := make([]*Entry, 0, len(j.order))
	for _, name := range j.order {
		out = append(out, j.entries[name])
	}
	return out
}

// Entry answers one entry by name.
func (j *Journal) Entry(name string) (*Entry, bool) {
	e, ok := j.entries[name]
	return e, ok
}

// Removed answers the removed facts the journal keeps for a workflow id, one per removed location.
func (j *Journal) Removed(workflowID string) []RemovedFact {
	var out []RemovedFact
	for _, name := range j.order {
		if e := j.entries[name]; e.Begin.WorkflowID == workflowID {
			out = append(out, e.facts()...)
		}
	}
	return out
}

// RemovedFacts answers every removed fact the journal keeps.
func (j *Journal) RemovedFacts() []RemovedFact {
	var out []RemovedFact
	for _, name := range j.order {
		out = append(out, j.entries[name].facts()...)
	}
	return out
}

// Stamp dates every closed entry whose close carried a null r and that has no stamp yet, so its TTL starts at
// the first pass end with a computable R.
func (j *Journal) Stamp(now R) error {
	r := json.RawMessage(strconv.FormatInt(int64(now), 10))
	for _, e := range j.Entries() {
		if e.Bad || e.Closed == "" || e.dated || e.Stamped {
			continue
		}
		if err := j.Append(&Row{E: e.Name, Op: opStamp, R: r}); err != nil {
			return err
		}
	}
	return nil
}

// Compact rewrites the journal without the entries it no longer needs: when no entry is open and every one is
// at least runRemovedTTL old, or when the file passes journalCompactSize. It keeps every open or unreadable
// entry whole and every run entry with a removed fact that is younger than runRemovedTTL or that keep(id) still
// needs (a directory of the id is on disk that is not proven a new execution). keep is called with removeMu held.
// A failure before the rename lands leaves the old journal in use; one after it closes the journal.
func (j *Journal) Compact(now R, nowOK bool, keep func(workflowID string) bool) (bool, error) {
	if j.broken != nil {
		return false, j.broken
	}
	if j.size <= journalCompactSize && !j.allAged(now, nowOK) {
		return false, nil
	}
	var b []byte
	dropped := false
	for _, l := range j.lines {
		if l.entry == "" || !j.kept(j.entries[l.entry], now, nowOK, keep) {
			dropped = true
			continue
		}
		b = append(b, l.raw...)
	}
	if !dropped {
		return false, nil
	}
	if err := j.rewrite(b); err != nil {
		return false, err
	}
	return true, nil
}

func (j *Journal) allAged(now R, nowOK bool) bool {
	for _, e := range j.entries {
		if e.Bad || !e.aged(now, nowOK, runRemovedTTL) {
			return false
		}
	}
	return true
}

func (j *Journal) kept(e *Entry, now R, nowOK bool, keep func(string) bool) bool {
	if e.Bad || e.Closed == "" {
		return true
	}
	if len(e.facts()) == 0 {
		return false
	}
	return !e.aged(now, nowOK, runRemovedTTL) || keep(e.Begin.WorkflowID)
}

// rewrite replaces the journal with b, then reopens the append descriptor and proves it is the new file:
// appends through the old descriptor would land on the replaced, unlinked inode and be lost at the next start.
func (j *Journal) rewrite(b []byte) error {
	repl, err := replaceJournal(j.dir, b)
	if err != nil {
		if errors.Is(err, ErrMovedUnsynced) {
			j.fail(err)
			return j.broken
		}
		return err
	}
	j.app.close()
	app, err := reopenAppend(j.dir, journalName, false)
	if err != nil {
		repl.close()
		j.broken = fmt.Errorf("%w: %w", ErrJournalUnread, err)
		return j.broken
	}
	if err := repl.verify(app); err != nil {
		app.close()
		j.broken = fmt.Errorf("%w: %w", ErrJournalUnread, err)
		return j.broken
	}
	j.app = app
	work := j.work
	if err := j.load(b); err != nil {
		j.fail(err)
		return j.broken
	}
	j.work = work
	return nil
}
