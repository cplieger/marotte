//go:build linux

package kirosession

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
	"golang.org/x/tools/go/packages"
)

// The free-site guard: every file of this package outside the trashfs files, and the three removal files of
// internal/agent, are held to allow-lists of imports, of os and unix objects, and of first-party calls, so a write,
// move or free can only be made through trashfs.

const (
	modulePath  = "github.com/cplieger/marotte"
	selfPath    = modulePath + "/internal/kirosession"
	chatPath    = modulePath + "/internal/chat"
	unixPath    = "golang.org/x/sys/unix"
	kirocliPath = "github.com/cplieger/go/kirocli"
	osFileType  = "*os.File"
	osRootType  = "*os.Root"
	runLogFile  = "run_log.go"
	trashfsFile = "trashfs.go"
)

// firstParty is every first-party module path prefix the guard holds to reviewedCalls; each ends in "/" so a
// lookalike host (go.escarcelle.dev.evil) never matches.
var firstParty = []string{"github.com/cplieger/", "go.escarcelle.dev/"}

var trashfsFiles = set(trashfsFile, "trashfs_linux.go")

var agentGuarded = set("run_host.go", runLogFile, "run_log_sweep.go")

// kirosessionImports is what any guarded file of this package may import; agentImports is each agent file's list.
var kirosessionImports = set("bytes", "cmp", "context", "crypto/rand", "crypto/sha256", "encoding/hex", "encoding/json",
	"errors", "fmt", "io/fs", "log/slog", "maps", "math", "os", "path/filepath", "slices", "strconv", "strings", "sync",
	"time", modulePath+"/internal/ids", unixPath, kirocliPath)

var agentImports = map[string]map[string]bool{
	"run_host.go": set("cmp", "context", "encoding/json", "errors", "fmt", "log/slog", "net/http", "regexp", "slices",
		"strings", "sync", "time", chatPath, modulePath+"/internal/command", modulePath+"/internal/durable", selfPath,
		modulePath+"/internal/launchrule", modulePath+"/internal/logsafe", modulePath+"/internal/marotte",
		modulePath+"/internal/runlease", modulePath+"/internal/schedule", modulePath+"/internal/translate",
		modulePath+"/internal/trigger", modulePath+"/internal/workflow"),
	runLogFile: set("context", "encoding/json", "errors", "fmt", "log/slog", "maps", "os", "path/filepath", "slices",
		"strings", "sync", "sync/atomic", "time", chatPath, modulePath+"/internal/ids", modulePath+"/internal/logsafe",
		modulePath+"/internal/marotte", modulePath+"/internal/rpcerr", modulePath+"/internal/runlease",
		modulePath+"/internal/subject", modulePath+"/internal/translate", modulePath+"/internal/turnlog",
		modulePath+"/internal/workflow"),
	"run_log_sweep.go": set("cmp", "context", "errors", "fmt", "io/fs", "log/slog", "os", "path/filepath", "slices",
		"sync", "time", chatPath),
}

// readOnly is every os and unix function or method a guarded file may use; every type, constant and variable of
// both packages is free.
var readOnly = set("os.Open", "os.ReadFile", "os.ReadDir", "os.Stat", "os.Lstat", "os.SameFile", "os.Getpid",
	"os.Hostname", "os.Getuid",
	"(*os.File).Read", "(*os.File).ReadAt", "(*os.File).ReadDir", "(*os.File).Readdirnames", "(*os.File).Stat",
	"(*os.File).Seek", "(*os.File).Fd", "(*os.File).Name", "(*os.File).Sync", "(*os.File).Close",
	"(*os.Root).Open", "(*os.Root).Stat", "(*os.Root).Lstat", "(*os.Root).Name", "(*os.Root).Close",
	unixPath+".Fstatat", unixPath+".Fstat", unixPath+".Statx", unixPath+".Fstatfs", unixPath+".ClockGettime",
	unixPath+".Close", "(*"+unixPath+".Timespec).Nano", "(*"+unixPath+".Timespec).Unix")

// readOnlyMethods is, per descriptor type, the methods an interface it is converted to may have.
var readOnlyMethods = map[string]map[string]bool{
	osFileType: set("Read", "ReadAt", "ReadDir", "Readdirnames", "Stat", "Seek", "Fd", "Name", "Sync", "Close"),
	osRootType: set("Open", "Stat", "Lstat", "Name", "Close"),
}

// flagged is the opens allowed with a constant flag: the flag argument's index and the bits it may carry.
var flagged = map[string]struct {
	arg   int
	extra int64
}{
	"os.OpenFile":         {1, 0},
	"(*os.Root).OpenFile": {1, 0},
	unixPath + ".Openat":  {2, unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_PATH},
	unixPath + ".Openat2": {-1, unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_PATH},
}

// reviewedCalls is every first-party function and method outside this package a guarded file calls, named with
// marotte's own prefix cut (shortName) and other modules by full path, each read to make no os or unix write in its body. Interface methods are named
// by their interface: (runDiskStore).RemoveFinishedRun is this package's removal.
var reviewedCalls = set(
	"chat.NoHeader", "ids.ValidSessionID", "(*chat.TurnRead).Entries", "(*chat.TurnRead).Range", "(*github.com/cplieger/go/keylock.Set[K]).Lock", "(*runlease.Store).SetDepth",
	"(*runlease.Store).List", "(*runlease.Store).Unread", "(*turnlog.Turn).Close", "(*turnlog.Turn).ID", "(*turnlog.Turn).Meter",
	"(*turnlog.Turn).OpenEntries", "(*turnlog.Turn).SealOpen",
	"(*turnlog.Turn).SetEngineError", "(chat.SessionOwners).Of",
	"(marotte.RunStatus).Active", "(marotte.RunStatus).Terminal", "(rpcerr.Mapped).Throttle",
	"(rpcerr.Mapped).Transient", "(runlease.Origin).ChatParented", "(wirenum.Counter).Uint64", "(workflow.StepRecord).Completed",
	"(workflow.StepRecord).Ended", "chat.OwnersOfChain", "command.StatusError", "command.StatusOf",
	"durable.Context", "ids.ValidChatID", "launchrule.ReasonText", "logsafe.Field", "marotte.ConcludeStopReason",
	"marotte.EngineWaitRefused", "marotte.ReplyUnread", "marotte.RunHostChatID", "marotte.ServeToolEntries",
	"marotte.ToolCallIDOfResult", "marotte.ToolCallOfEntry", "marotte.ToolCard", "rpcerr.AuthClass",
	"translate.DocKeyFromAbs",
	kirocliPath+".ParseSessionID", kirocliPath+".SessionDir", kirocliPath+".SessionDirs", kirocliPath+".ReadSessionRecord",
	kirocliPath+".DecodeSessionRecord", "("+kirocliPath+".SessionID).String",
	"trigger.EventLabel", "turnlog.Open", "workflow.Classify", "workflow.DecodeInspect", "workflow.PathKey",
)

// reviewedAgentCalls is the same for internal/agent's own functions outside its three guarded files.
var reviewedAgentCalls = set(
	"(*Runs).admitRunWork", "(*Runs).armDeadline", "(*Runs).attachableChat", "(*Runs).attachedSlot", "(*Runs).bounded",
	"(*Runs).cellFor", "(*Runs).chatForSession", "(*Runs).checkRunDefaults", "(*Runs).claimTermination",
	"(*Runs).clearBlockingOrphan", "(*Runs).clearCancelRetries", "(*Runs).clearEnd", "(*Runs).clearHeals",
	"(*Runs).clearPending", "(*Runs).clearStopping", "(*Runs).closedSinceCheck", "(*Runs).controlSerialized", "(*Runs).deleteRunLog",
	"(*Runs).ensureResident", "(*Runs).findHoldsAsync", "(*Runs).finishTermination", "(*Runs).forgetBounds", "(*Runs).freeRunLog",
	"(*Runs).grantAttached", "(*Runs).grantEventRetryLease", "(*Runs).grantLease", "(*Runs).grantRetryLease",
	"(*Runs).handBackAbandoned", "(*Runs).healsSpent", "(*Runs).kickCell", "(*Runs).kickChat", "(*Runs).lease",
	"(*Runs).leaseStore", "(*Runs).list", "(*Runs).markRunAlive", "(*Runs).onNotify",
	"(*Runs).openChatSeat", "(*Runs).parentlessHost", "(*Runs).rawInspect", "(*Runs).readAsks", "(*Runs).readEnding",
	"(*Runs).rearmRetried", "(*Runs).reconcileLeasePresence", "(*Runs).recordHost", "(*Runs).recordKeepChats",
	"(*Runs).recordedNow",
	"(*Runs).recordParentSession", "(*Runs).recordScheduleOutcome", "(*Runs).refillDeadline",
	"(*Runs).registerPending", "(*Runs).releaseLease", "(*Runs).repliedPending",
	"(*Runs).residentRunHost", "(*Runs).residentUntil", "(*Runs).restartLife", "(*Runs).retryHolders",
	"(*Runs).retryHostSecurity", "(*Runs).sendStepWords", "(*Runs).settleMissedEnd", "(*Runs).settleOver", "(*Runs).shutHeadway", "(*Runs).stopSerialized",
	"(*Runs).stopVerb", "(*Runs).transition", "(*Runs).unreported", "(*Runs).write", "(*Runtime).dispatchWorkspace",
	"(*Runtime).handleRunStepFrame", "(*Runtime).handleTerminalRequest", "(*answerFold).reset",
	"(*answerFold).see", "(*answerFold).silent", "(*askCell).acquire", "(*askCell).holdRefusal",
	"(*askCell).release", "(*askCell).sendingPending", "(*bridgeCoordinator).closeBridge",
	"(*bridgeCoordinator).goRunForward", "(*bridgeManager).get", "(*bridgeManager).insert",
	"(*chatLifecycle).beginWork", "(*chatLifecycle).endedNow", "(*drivenHost).call", "(*engineOwner).acquire",
	"(*engineOwner).isReady", "(*engineOwner).openSession", "(*engineOwner).poke", "(*engineOwner).rawCall",
	"(*engineOwner).recipeTrust", "(*engineOwner).stallAware", "(*engineOwner).untrustedNow",
	"(*engineRouter).forgetWorkflow", "(*engineRouter).registerOwner", "(*hostRelay).begin",
	"(*inbound).handleFSRequest", "(*inbound).handleKiroClientRequest", "(*inbound).handleKiroFSRequest",
	"(*inbound).handleKiroSearchRequest", "(*inbound).handleKiroSecretRequest", "(*inbound).handleKiroWorkspaceRequest",
	"(*launchHosts).claim",
	"(*launchHosts).name", "(*launchOrigin).ruleID", "(*launchOrigin).scheduleRow", "(*launchRequest).markSent",
	"(*launchRequest).prepareContext", "(*launchRequest).stamp", "(*lifetime).afterUnlessDraining", "(*lifetime).answerDeadline",
	"(*lifetime).derivedContext", "(*lifetime).enterUnlessDraining", "(*lifetime).goUnlessDraining", "(*lifetime).inWorkspaceRoot",
	"(*recipeCatalog).display", "(*recipeCatalog).heldCatalog", "(*recipeCatalog).heldNow", "(*recipeCatalog).live",
	"(*retryMarks).clear",
	"(*retryMarks).mark", "(*runAttention).healed", "(*runAttention).healing", "(*runDeletion).settle",
	"(*runLifecycle).admit", "(*runLifecycle).beginDelete", "(*runOwners).hold", "(*runOwners).holdAlways",
	"(*runTurn).countsTowardSilence", "(*sessionSettle).settle", "(*sharedBridge).SessionID",
	"(*sharedBridge).attach", "(*sharedBridge).closeOwned", "(*sharedBridge).setReady", "(*sharedBridge).useRun",
	"(*signInAsks).mark",
	"(*stepClose).end", "(*stepClose).mayBeBroken", "(*stepClose).mayNote", "(*stepClose).recordedGrade",
	"(*stepClose).withGrade", "(*stepSteers).lock", "(TriggerConfirmer).NameAttempt",
	"(TriggerConfirmer).PruneAbandoned", "(engineHandle).Call", "(engineSession).CallLate", "(launchOrigin).runLabel",
	"(runAdmission).settle", "(runChatReader).Get", "(runChatReader).Lookup", "(runChatReader).SessionOwners",
	"(runDiskStore).RemoveFinishedRun", "(runDiskStore).RunsOnDisk", "(runLease).end",
	"(runTranslator).ForgetRunSteps", "(stepCalls).titles", "askByID", "attachNewRefusal", "attachedLaunch", "byRule",
	"carryFailedReturn", "chatHeld", "classLaunch", "classifyRecipeListErr", "containerNode", "dockText", "headOf",
	"hostSecurityOf", "isHoldReason", "logRemoved", "manualLaunch", "newHostRelay", "newSharedBridge", "nodeIDOf", "printedLine",
	"refuseAttach", "removalWaitable", "respondOn", "scheduledLaunch", "scrubLog", "stepCloseOf", "topStepOf", "triggeredLaunch",
	"turnCloseOf", "turnVersion", "verdictOf", "workflowNotFound",
)

// shortName cuts marotte's own prefix from a function's full name: (*runlease.Store).Get, (*Runs).lease. Another
// module keeps its path, so go.escarcelle.dev/command.StatusError never reads as marotte's command.StatusError.
func shortName(full string) string {
	for _, p := range []string{modulePath + "/internal/agent.", modulePath + "/internal/"} {
		full = strings.ReplaceAll(full, p, "")
	}
	return full
}

// entryLogWriter is run_log.go's one exception: the log is opened only where the run's delete hold admits it.
var (
	entryLogOpeners = set("recordHost", "liveDir")
	entryLogMethods = set("Append", "AppendLate", "NoteRan", "OpenTurn", "All", "SnapshotTurns", "TurnHighWater",
		"Ran", "PathOwner", "Remove")
)

func firstPartyPath(path string) bool {
	return slices.ContainsFunc(firstParty, func(p string) bool { return strings.HasPrefix(path, p) })
}

func set(names ...string) map[string]bool {
	m := make(map[string]bool, len(names))
	for _, n := range names {
		m[n] = true
	}
	return m
}

// violation is one guarded use: where it is and which rule refused it.
type violation struct {
	pos  token.Position
	rule string
	what string
}

func (v violation) String() string {
	return fmt.Sprintf("%s:%d: %s: %s", filepath.Base(v.pos.Filename), v.pos.Line, v.rule, v.what)
}

const (
	ruleImport     = "import not on the file's list"
	ruleOSUnix     = "os or unix function not on the read-only list"
	ruleFlag       = "open flag not a read-only constant"
	ruleValue      = "flagged open used as a value"
	ruleFirstParty = "first-party call not reviewed"
	ruleEntryLog   = "entry log writer outside its exception"
	ruleField      = "field of a trashfs type outside trashfs"
	ruleConvert    = "descriptor converted to an interface with a mutating or unknown method"
)

// loadGuarded loads patterns relative to this package's directory, failing on any load or type error.
func loadGuarded(t *testing.T, patterns ...string) []*packages.Package {
	t.Helper()
	return loadPackages(t, &packages.Config{}, patterns...)
}

// loadPackages loads patterns under cfg with the mode the guard reads, failing on any load or type error.
func loadPackages(t *testing.T, cfg *packages.Config, patterns ...string) []*packages.Package {
	t.Helper()
	cfg.Mode = packages.NeedName | packages.NeedFiles | packages.NeedImports | packages.NeedTypes |
		packages.NeedTypesInfo | packages.NeedSyntax
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		t.Fatalf("load %v: %v", patterns, err)
	}
	for _, p := range pkgs {
		for _, e := range p.Errors {
			t.Fatalf("load %s: %v", p.PkgPath, e)
		}
	}
	return pkgs
}

// guarded answers whether a file of pkg is held to the lists.
func guarded(pkg *packages.Package, file string) bool {
	base := filepath.Base(file)
	if strings.HasSuffix(pkg.PkgPath, "/internal/agent") {
		return agentGuarded[base]
	}
	return !trashfsFiles[base]
}

// freeSiteViolations answers every guarded use in pkgs.
func freeSiteViolations(pkgs []*packages.Package) []violation {
	var out []violation
	for _, pkg := range pkgs {
		for _, f := range pkg.Syntax {
			name := pkg.Fset.Position(f.Pos()).Filename
			if !guarded(pkg, name) {
				continue
			}
			c := &guardCheck{pkg: pkg, file: f, base: filepath.Base(name)}
			c.run()
			out = append(out, c.found...)
		}
	}
	return out
}

type guardCheck struct {
	pkg   *packages.Package
	file  *ast.File
	base  string
	stack []ast.Node
	found []violation
}

func (c *guardCheck) add(n ast.Node, rule, what string) {
	c.found = append(c.found, violation{pos: c.pkg.Fset.Position(n.Pos()), rule: rule, what: what})
}

func (c *guardCheck) run() {
	allowed := kirosessionImports
	if l, ok := agentImports[c.base]; ok {
		allowed = l
	}
	for _, imp := range c.file.Imports {
		if p := strings.Trim(imp.Path.Value, `"`); !allowed[p] {
			c.add(imp, ruleImport, p)
		}
	}
	ast.Inspect(c.file, func(n ast.Node) bool {
		if n == nil {
			c.stack = c.stack[:len(c.stack)-1]
			return true
		}
		c.stack = append(c.stack, n)
		switch n := n.(type) {
		case *ast.Ident:
			c.ident(n)
		case *ast.CallExpr:
			c.call(n)
		case *ast.AssignStmt:
			if len(n.Lhs) == len(n.Rhs) {
				for i, r := range n.Rhs {
					c.convert(r, c.pkg.TypesInfo.TypeOf(n.Lhs[i]))
				}
			}
		case *ast.ValueSpec:
			if n.Type != nil {
				for _, v := range n.Values {
					c.convert(v, c.pkg.TypesInfo.TypeOf(n.Type))
				}
			}
		case *ast.ReturnStmt:
			c.returns(n)
		case *ast.CompositeLit:
			c.composite(n)
		case *ast.SendStmt:
			if ch, ok := c.pkg.TypesInfo.TypeOf(n.Chan).Underlying().(*types.Chan); ok {
				c.convert(n.Value, ch.Elem())
			}
		}
		return true
	})
}

// parent answers the node enclosing the top of the stack, skipping parentheses.
func (c *guardCheck) parent(depth int) ast.Node {
	for i := len(c.stack) - 1 - depth; i >= 0; i-- {
		if _, ok := c.stack[i].(*ast.ParenExpr); !ok {
			return c.stack[i]
		}
		depth++
	}
	return nil
}

// enclosingFunc answers the name of the declared function around the current node.
func (c *guardCheck) enclosingFunc() string {
	for _, n := range slices.Backward(c.stack) {
		if d, ok := n.(*ast.FuncDecl); ok {
			return d.Name.Name
		}
	}
	return ""
}

func (c *guardCheck) ident(id *ast.Ident) {
	obj := c.pkg.TypesInfo.Uses[id]
	switch obj := obj.(type) {
	case *types.Func:
		c.function(id, obj.Origin())
	case *types.Var:
		if obj.IsField() && c.declaredInTrashfs(obj.Pos(), obj.Pkg()) {
			c.add(id, ruleField, obj.Name())
		}
	}
}

func (c *guardCheck) declaredInTrashfs(pos token.Pos, pkg *types.Package) bool {
	if pkg == nil || !pos.IsValid() {
		return false
	}
	return trashfsFiles[filepath.Base(c.pkg.Fset.Position(pos).Filename)]
}

func (c *guardCheck) function(id *ast.Ident, fn *types.Func) {
	pkg := fn.Pkg()
	if pkg == nil {
		return
	}
	name := fn.FullName()
	switch path := pkg.Path(); {
	case path == "os" || path == unixPath:
		if readOnly[name] {
			return
		}
		if _, ok := flagged[name]; ok {
			if call := c.calledAs(id); call != nil {
				return // call checks the flag
			}
			c.add(id, ruleValue, name)
			return
		}
		c.add(id, ruleOSUnix, name)
	case path == c.pkg.PkgPath:
		if file := filepath.Base(c.pkg.Fset.Position(fn.Pos()).Filename); !guarded(c.pkg, file) && !trashfsFiles[file] {
			c.firstParty(id, fn, name)
		}
	case path == selfPath:
	case firstPartyPath(path):
		c.firstParty(id, fn, name)
	}
}

func (c *guardCheck) firstParty(id *ast.Ident, fn *types.Func, name string) {
	if c.base == runLogFile && fn.Pkg().Path() == chatPath {
		if fn.Name() == "OpenEntryLog" {
			if !entryLogOpeners[c.enclosingFunc()] {
				c.add(id, ruleEntryLog, name+" in "+c.enclosingFunc())
			}
			return
		}
		if recv := fn.Signature().Recv(); recv != nil && types.TypeString(recv.Type(), nil) == "*"+chatPath+".EntryLog" {
			if !entryLogMethods[fn.Name()] {
				c.add(id, ruleEntryLog, name)
			}
			return
		}
	}
	short := shortName(name)
	if fn.Pkg().Path() == c.pkg.PkgPath {
		if !reviewedAgentCalls[short] {
			c.add(id, ruleFirstParty, name)
		}
		return
	}
	if !reviewedCalls[short] {
		c.add(id, ruleFirstParty, name)
	}
}

// calledAs answers the call whose function id names, or nil when id is used as a value.
func (c *guardCheck) calledAs(id *ast.Ident) *ast.CallExpr {
	fun := ast.Expr(id)
	depth := 1
	if sel, ok := c.parent(1).(*ast.SelectorExpr); ok && sel.Sel == id {
		fun = sel
		depth = 2
	}
	if call, ok := c.parent(depth).(*ast.CallExpr); ok && ast.Unparen(call.Fun) == fun {
		return call
	}
	return nil
}

func (c *guardCheck) call(call *ast.CallExpr) {
	info := c.pkg.TypesInfo
	tv, ok := info.Types[call.Fun]
	if !ok {
		return
	}
	if tv.IsType() {
		if len(call.Args) == 1 {
			c.convert(call.Args[0], tv.Type)
		}
		return
	}
	if fn := calleeFunc(info, call.Fun); fn != nil {
		c.flag(call, fn.FullName())
	}
	sig, ok := tv.Type.Underlying().(*types.Signature)
	if !ok {
		return
	}
	params := sig.Params()
	for i, arg := range call.Args {
		var want types.Type
		switch {
		case sig.Variadic() && i >= params.Len()-1 && !call.Ellipsis.IsValid():
			want = params.At(params.Len() - 1).Type().(*types.Slice).Elem()
		case i < params.Len():
			want = params.At(i).Type()
		}
		c.convert(arg, want)
	}
}

func calleeFunc(info *types.Info, fun ast.Expr) *types.Func {
	switch f := ast.Unparen(fun).(type) {
	case *ast.Ident:
		fn, _ := info.Uses[f].(*types.Func)
		return fn
	case *ast.SelectorExpr:
		fn, _ := info.Uses[f.Sel].(*types.Func)
		return fn
	}
	return nil
}

// flag refuses a flagged open whose flag is not a constant within its rule.
func (c *guardCheck) flag(call *ast.CallExpr, name string) {
	rule, ok := flagged[name]
	if !ok {
		return
	}
	if rule.arg < 0 {
		c.openHow(call, rule.extra)
		return
	}
	if rule.arg >= len(call.Args) || !c.readOnlyFlag(call.Args[rule.arg], rule.extra) {
		c.add(call, ruleFlag, name)
	}
}

func (c *guardCheck) readOnlyFlag(e ast.Expr, extra int64) bool {
	tv := c.pkg.TypesInfo.Types[e]
	if tv.Value == nil {
		return false
	}
	v, exact := constant.Int64Val(constant.ToInt(tv.Value))
	return exact && v&^extra == unix.O_RDONLY
}

// openHow accepts Openat2 only with an &unix.OpenHow literal whose Flags is a read-only constant.
func (c *guardCheck) openHow(call *ast.CallExpr, extra int64) {
	ok := false
	if len(call.Args) == 3 {
		if u, isAddr := ast.Unparen(call.Args[2]).(*ast.UnaryExpr); isAddr && u.Op == token.AND {
			if lit, isLit := ast.Unparen(u.X).(*ast.CompositeLit); isLit {
				ok = true
				for _, el := range lit.Elts {
					kv, isKV := el.(*ast.KeyValueExpr)
					if !isKV {
						ok = false
						break
					}
					if k, _ := kv.Key.(*ast.Ident); k != nil && k.Name == "Flags" && !c.readOnlyFlag(kv.Value, extra) {
						ok = false
					}
				}
			}
		}
	}
	if !ok {
		c.add(call, ruleFlag, unixPath+".Openat2")
	}
}

func (c *guardCheck) returns(r *ast.ReturnStmt) {
	var sig *types.Signature
	for i := len(c.stack) - 1; i >= 0 && sig == nil; i-- {
		switch f := c.stack[i].(type) {
		case *ast.FuncLit:
			sig, _ = c.pkg.TypesInfo.TypeOf(f).(*types.Signature)
		case *ast.FuncDecl:
			if obj, ok := c.pkg.TypesInfo.Defs[f.Name].(*types.Func); ok {
				sig = obj.Signature()
			}
		}
	}
	if sig == nil || sig.Results().Len() != len(r.Results) {
		return
	}
	for i, e := range r.Results {
		c.convert(e, sig.Results().At(i).Type())
	}
}

func (c *guardCheck) composite(lit *ast.CompositeLit) {
	t := c.pkg.TypesInfo.TypeOf(lit)
	if t == nil {
		return
	}
	if named, ok := types.Unalias(t).(*types.Named); ok {
		if _, isStruct := named.Underlying().(*types.Struct); isStruct && len(lit.Elts) > 0 &&
			c.declaredInTrashfs(named.Obj().Pos(), named.Obj().Pkg()) {
			if _, keyed := lit.Elts[0].(*ast.KeyValueExpr); !keyed {
				c.add(lit, ruleField, named.Obj().Name()+" literal")
			}
		}
	}
	switch u := t.Underlying().(type) {
	case *types.Struct:
		for i, el := range lit.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				c.convert(kv.Value, c.pkg.TypesInfo.TypeOf(kv.Key))
			} else if i < u.NumFields() {
				c.convert(el, u.Field(i).Type())
			}
		}
	case *types.Slice, *types.Array, *types.Map:
		elem := u.(interface{ Elem() types.Type }).Elem()
		for _, el := range lit.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				if m, isMap := u.(*types.Map); isMap {
					c.convert(kv.Key, m.Key())
				}
				el = kv.Value
			}
			c.convert(el, elem)
		}
	}
}

// convert refuses a descriptor converted to an interface with any method outside its read-only set; the empty
// interface is refused too, since its holder can assert any method back.
func (c *guardCheck) convert(e ast.Expr, to types.Type) {
	if to == nil {
		return
	}
	iface, ok := to.Underlying().(*types.Interface)
	if !ok {
		return
	}
	from := c.pkg.TypesInfo.TypeOf(e)
	if from == nil {
		return
	}
	allowed, ok := readOnlyMethods[types.TypeString(from, nil)]
	if !ok {
		return
	}
	if iface.NumMethods() == 0 {
		c.add(e, ruleConvert, types.TypeString(from, nil)+" to "+types.TypeString(to, nil))
		return
	}
	for m := range iface.Methods() {
		if !allowed[m.Name()] {
			c.add(e, ruleConvert, types.TypeString(from, nil)+" to "+types.TypeString(to, nil)+" ("+m.Name()+")")
			return
		}
	}
}

// redFixtures names, for each fixture file of testdata/freesites/red, the rules it must trip.
var redFixtures = map[string][]string{
	"unix_open_trunc.go":   {ruleOSUnix},
	"unix_creat.go":        {ruleOSUnix},
	"unix_rename.go":       {ruleOSUnix},
	"openat_rdwr.go":       {ruleFlag, ruleOSUnix},
	"openat_trunc.go":      {ruleFlag},
	"openat2_variable.go":  {ruleFlag},
	"openat2_write.go":     {ruleFlag},
	"exec.go":              {ruleImport},
	"ioutil.go":            {ruleImport},
	"syscall.go":           {ruleImport},
	"journal_write.go":     {ruleOSUnix},
	"journal_truncate.go":  {ruleOSUnix},
	"beats_writefile.go":   {ruleOSUnix},
	"helper_call.go":       {ruleFirstParty},
	runLogFile:             {ruleEntryLog},
	"openroot.go":          {ruleOSUnix},
	"method_value.go":      {ruleOSUnix},
	"unlinkat_arg.go":      {ruleOSUnix},
	"create.go":            {ruleOSUnix},
	"link.go":              {ruleOSUnix},
	"openfile_variable.go": {ruleFlag},
	"openfile_value.go":    {ruleValue},
	"fprintf_field.go":     {ruleField, ruleConvert},
	"json_encoder.go":      {ruleConvert},
	"slog_handler.go":      {ruleConvert},
	"var_writer.go":        {ruleConvert},
	"truncater.go":         {ruleConvert},
	"return_writer.go":     {ruleConvert},
	"send_writer.go":       {ruleConvert},
	"literal_writer.go":    {ruleConvert},
	"slice_writer.go":      {ruleConvert},
	"empty_interface.go":   {ruleConvert},
	"trashfs_literal.go":   {ruleField},
	"trashfs_keyed.go":     {ruleField},
}

func TestFreeSites_EveryBypassFails(t *testing.T) {
	pkgs := loadGuarded(t, "./testdata/freesites/red")
	byFile := map[string][]violation{}
	for _, v := range freeSiteViolations(pkgs) {
		byFile[filepath.Base(v.pos.Filename)] = append(byFile[filepath.Base(v.pos.Filename)], v)
	}
	for _, f := range pkgs[0].Syntax {
		base := filepath.Base(pkgs[0].Fset.Position(f.Pos()).Filename)
		if !trashfsFiles[base] && redFixtures[base] == nil {
			t.Errorf("fixture %s has no expected rules", base)
		}
	}
	for file, rules := range redFixtures {
		for _, rule := range rules {
			if !slices.ContainsFunc(byFile[file], func(v violation) bool { return v.rule == rule }) {
				t.Errorf("%s: the guard did not refuse it for %q; found %v", file, rule, byFile[file])
			}
		}
	}
	if got := byFile[runLogFile]; len(got) != 2 {
		t.Errorf("run_log.go: want the OpenEntryLog outside its openers and Rewrite refused, got %v", got)
	}
}

func TestFreeSites_AllowedReadsPass(t *testing.T) {
	if got := freeSiteViolations(loadGuarded(t, "./testdata/freesites/green")); len(got) != 0 {
		t.Fatalf("the allowed reads were refused: %v", got)
	}
}

// TestFreeSites_MutatingInterfacesFail checks the read-only method-set rule over every conversion form.
func TestFreeSites_MutatingInterfacesFail(t *testing.T) {
	pkgs := loadGuarded(t, "./testdata/freesites/red")
	var got []string
	for _, v := range freeSiteViolations(pkgs) {
		if v.rule == ruleConvert {
			got = append(got, filepath.Base(v.pos.Filename))
		}
	}
	want := []string{
		"truncater.go", "var_writer.go", "return_writer.go", "literal_writer.go", "json_encoder.go",
		"slog_handler.go", "fprintf_field.go", "empty_interface.go", "send_writer.go", "slice_writer.go",
	}
	for _, file := range want {
		if !slices.Contains(got, file) {
			t.Errorf("%s: a descriptor reached a mutating interface unrefused", file)
		}
	}
}

func TestFreeSites_FirstPartyPath(t *testing.T) {
	for path, want := range map[string]bool{
		"github.com/cplieger/go/keylock":  true,
		"go.escarcelle.dev/ssrf":          true,
		"go.escarcelle.dev.evil/x":        false,
		"github.com/cplieger-evil/x":      false,
		"evil.example/go.escarcelle.dev/": false,
		"golang.org/x/sys/unix":           false,
	} {
		if got := firstPartyPath(path); got != want {
			t.Errorf("firstPartyPath(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestFreeSites_ShortNameCutsOnlyMarottePrefixes(t *testing.T) {
	for full, want := range map[string]string{
		"(*github.com/cplieger/go/keylock.Set[K]).Lock":   "(*github.com/cplieger/go/keylock.Set[K]).Lock",
		"go.escarcelle.dev/command.StatusError":           "go.escarcelle.dev/command.StatusError",
		modulePath + "/internal/command.StatusError":      "command.StatusError",
		"(*" + modulePath + "/internal/agent.Runs).lease": "(*Runs).lease",
	} {
		if got := shortName(full); got != want {
			t.Errorf("shortName(%q) = %q, want %q", full, got, want)
		}
	}
}

// TestFreeSites_VanityModuleCallsAreHeld loads a fixture module that calls two go.escarcelle.dev packages and a
// lookalike host: both first-party calls trip the reviewed list, and the lookalike's call is not first party.
func TestFreeSites_VanityModuleCallsAreHeld(t *testing.T) {
	root := t.TempDir()
	mod := []string{"module example.com/fixture", "", "go 1.24", ""}
	imports := []string{"package fixture", "", "import ("}
	calls := []string{")", "", "func Use() {"}
	for i, dep := range []struct{ path, pkg, fn string }{
		{"go.escarcelle.dev/ssrf", "ssrf", "Remove"},
		{"go.escarcelle.dev/command", "command", "StatusError"},
		{"go.escarcelle.dev.evil/x", "x", "Remove"},
	} {
		dir := fmt.Sprintf("dep%d", i)
		writeFile(t, filepath.Join(root, dir, "go.mod"), "module "+dep.path+"\n\ngo 1.24\n")
		writeFile(t, filepath.Join(root, dir, "dep.go"), "package "+dep.pkg+"\n\nfunc "+dep.fn+"() {}\n")
		mod = append(mod, "require "+dep.path+" v0.0.0", "replace "+dep.path+" => ./"+dir)
		imports = append(imports, fmt.Sprintf("\t%q", dep.path))
		calls = append(calls, "\t"+dep.pkg+"."+dep.fn+"()")
	}
	writeFile(t, filepath.Join(root, "go.mod"), strings.Join(mod, "\n")+"\n")
	writeFile(t, filepath.Join(root, "use.go"), strings.Join(append(imports, append(calls, "}")...), "\n")+"\n")
	cfg := &packages.Config{Dir: root, Env: append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local")}
	var got []string
	for _, v := range freeSiteViolations(loadPackages(t, cfg, ".")) {
		if v.rule == ruleFirstParty {
			got = append(got, v.what)
		}
	}
	if want := []string{"go.escarcelle.dev/ssrf.Remove", "go.escarcelle.dev/command.StatusError"}; !slices.Equal(got, want) {
		t.Errorf("first-party violations = %q, want %q", got, want)
	}
}
