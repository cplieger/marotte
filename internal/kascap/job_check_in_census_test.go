package kascap

import (
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"strconv"
	"testing"
)

const (
	jobCheckInSource = "../translate/job_updates.go"
	wakeReasonSource = "../translate/wire.go"
)

var (
	// steeringIDPrefixRe is steeringMessageIdFor's prefix table, capturing the notification prefix and the function.
	steeringIDPrefixRe = regexp.MustCompile(`\{user:"steer-",notification:"([^"]+)"\};` + jsIdent + `\((` + jsIdent +
		`),"steeringMessageIdFor"\)`)
	// jobCheckInIDRe is jobCheckInNotice's row id, capturing the id function.
	jobCheckInIDRe = regexp.MustCompile(`(` + jsIdent + `)\("notification",` + "`job-\\$\\{" + jsIdent + `\.jobId\}-check-in-\$\{` +
		jsIdent + "\\}`" + `\)`)
	// jobEndIDRe is jobEndMessageId, capturing the id function.
	jobEndIDRe = regexp.MustCompile(`return (` + jsIdent + `)\("notification",` + "`job-\\$\\{" + jsIdent + "\\}`" + `\)\}` +
		jsIdent + `\(` + jsIdent + `,"jobEndMessageId"\)`)
	// jobCheckInWakeRe is JobCheckIns' wake: its row's notification names no job, and it wakes under a reason it captures.
	jobCheckInWakeRe = regexp.MustCompile(`=\{kind:"system-notification",status:"info",notifyId:` + jsIdent + `\},[^;]{0,300};` +
		`try\{[\s\S]{0,400}?"jobs\.check_in\.woke"[\s\S]{0,400}?promptMeta\(` + jsIdent + `,"([a-z-]+)"\)`)
)

// TestJobCheckInMatchesTheBundle pins what internal/translate tells a job check-in's wake apart by: KAS wakes for it
// under the reason a job's end uses, after a row with no jobId whose id isJobCheckIn reads and a job end's id is not.
func TestJobCheckInMatchesTheBundle(t *testing.T) {
	re := declaredRegexp(t, jobCheckInSource, "jobCheckInID")
	endReason := declaredConst(t, wakeReasonSource, "reasonJobEndWake")
	forEachBundle(t, func(t *testing.T, b bundle) {
		prefixes := steeringIDPrefixRe.FindAllStringSubmatch(b.src, -1)
		checkIns := jobCheckInIDRe.FindAllStringSubmatch(b.src, -1)
		ends := jobEndIDRe.FindAllStringSubmatch(b.src, -1)
		if len(prefixes) != 1 || len(checkIns) != 1 || len(ends) != 1 ||
			checkIns[0][1] != prefixes[0][2] || ends[0][1] != prefixes[0][2] {
			t.Fatalf("found %d steering id tables, %d check-in ids and %d job end ids, want 1 each built by the table's "+
				"function; re-read JobCheckIns before keeping jobCheckInID", len(prefixes), len(checkIns), len(ends))
		}
		prefix := prefixes[0][1]
		if checkIn := prefix + "job-7-check-in-1"; !re.MatchString(checkIn) {
			t.Errorf("jobCheckInID does not match the check-in id %q", checkIn)
		}
		if end := prefix + "job-7"; re.MatchString(end) {
			t.Errorf("jobCheckInID matches the job end id %q", end)
		}
		wakes := jobCheckInWakeRe.FindAllStringSubmatch(b.src, -1)
		if len(wakes) != 1 || wakes[0][1] != endReason {
			t.Errorf("found %d check-in wakes %v, want one with no jobId on its row, under %q; a reason of its own "+
				"replaces the check-in memory (internal/translate wakeMemory.checkIns)", len(wakes), wakes, endReason)
		}
	})
}

// declaredRegexp compiles the regexp.MustCompile string literal var name holds in the Go source at path.
func declaredRegexp(t *testing.T, path, name string) *regexp.Regexp {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var pattern string
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || len(spec.Names) != 1 || spec.Names[0].Name != name || len(spec.Values) != 1 {
			return true
		}
		if call, ok := spec.Values[0].(*ast.CallExpr); ok && len(call.Args) == 1 {
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				pattern, _ = strconv.Unquote(lit.Value)
			}
		}
		return false
	})
	if pattern == "" {
		t.Fatalf("%s: no %s = regexp.MustCompile(<string literal>)", path, name)
	}
	return regexp.MustCompile(pattern)
}
