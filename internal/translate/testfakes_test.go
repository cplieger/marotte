package translate

import (
	"context"
	"strconv"

	"github.com/cplieger/marotte/internal/marotte"
)

// nopChatRecords is a chatRecords whose every method is a no-op, for embedding in a double
// that overrides only the calls its test observes.
type nopChatRecords struct{}

func (nopChatRecords) Lookup(context.Context, marotte.ChatID) (*marotte.Chat, bool, error) {
	return nil, false, nil
}

func (nopChatRecords) Mutate(context.Context, marotte.ChatID, func(*marotte.Chat, bool) bool) (string, error) {
	return "", nil
}

func (nopChatRecords) PromptTexts(context.Context, marotte.ChatID) ([]string, error) {
	return nil, nil
}

func (nopChatRecords) EmptyCompactions(context.Context, marotte.ChatID) (int, error) { return 0, nil }

func (nopChatRecords) DepartedName(marotte.ChatID) (string, bool) { return "", false }

func (nopChatRecords) UnsettledWorkflowMessages(context.Context, marotte.ChatID) ([]marotte.WorkflowMessage, error) {
	return nil, nil
}

func (nopChatRecords) WakeCauses(context.Context, marotte.ChatID, string) (marotte.WakeCauses, error) {
	return marotte.WakeCauses{}, nil
}

func (nopChatRecords) AwaitsRunName(context.Context, marotte.ChatID, string) (bool, error) {
	return false, nil
}

var _ chatRecords = nopChatRecords{}

// recStore is a chatRecords whose every call answers err, counting header writes, so a
// test can stage a chat the store refuses and observe each write site's report.
type recStore struct {
	nopChatRecords
	err         error
	mutateCalls int
}

func (s *recStore) Mutate(_ context.Context, _ marotte.ChatID, fn func(*marotte.Chat, bool) bool) (string, error) {
	s.mutateCalls++
	if s.err != nil {
		return "", s.err
	}
	if fn != nil {
		_ = fn(&marotte.Chat{}, true)
	}
	return strconv.Itoa(s.mutateCalls), nil
}

func (s *recStore) PromptTexts(context.Context, marotte.ChatID) ([]string, error) {
	return nil, s.err
}

func (s *recStore) EmptyCompactions(context.Context, marotte.ChatID) (int, error) {
	return 0, s.err
}

var _ chatRecords = (*recStore)(nil)

// nopMCPRecorder is a no-op mcpRecorder for the handler benchmarks, which drive frames
// whose MCP side effects they do not assert on.
type nopMCPRecorder struct{}

func (nopMCPRecorder) RecordSessionStatus(context.Context, marotte.SessionID, MCPSessionStatus) {}

func (nopMCPRecorder) NoteMCPCallDisconnected(context.Context, marotte.ChatID, marotte.SessionID, string) {
}

var _ mcpRecorder = nopMCPRecorder{}

// hostDouble names every role a Translator takes, so one value fills every slot of Roles.
// Test-only: production wires each role to its own owner.
type hostDouble interface {
	Broadcaster
	pendingPermAdder
	pusher
	sessionResolver
	terminalReader
	hookTriggers
	modelCatalog
	runOriginAccess
	runBoundsAccess
	turnInterruptAccess
	turnMetering
	compactionObserver
	chatRecords
	turnAccess
	RunAppender
	turnBoundary
	RecordFromDiffs(chatID marotte.ChatID, diffs []marotte.ToolDiff, turn int, kind string)
	sentSteers
	steerBuffer
	MCPRecorder() mcpRecorder
	SubagentLogs() SubagentAppender
	governanceAccess
	// A method here so rolesOf fills it per fixture.
	WorkDir() string
}

func rolesOf(d hostDouble) *Roles {
	return &Roles{
		Bus:           d,
		Chats:         d,
		Turns:         d,
		Runs:          d,
		Subagents:     d.SubagentLogs(),
		Bracket:       d,
		Lines:         d,
		Steers:        d,
		SteerBuffer:   d,
		PendingPerms:  d,
		Push:          d,
		Sessions:      d,
		Terminals:     d,
		HookTriggers:  d,
		Catalog:       d,
		WorkDir:       d.WorkDir(),
		MCP:           d.MCPRecorder(),
		Governance:    d,
		RunOrigin:     d,
		RunBounds:     d,
		TurnInterrupt: d,
		Metering:      d,
		Compaction:    d,
		AppViews:      noAppViews{},
		Jobs:          noJobHolds{},
		Reloads:       noReloads{},
	}
}

// noReloads marks no session.
type noReloads struct{}

func (noReloads) ModelWithdrawn(marotte.ChatID) {}

// noJobHolds holds nothing for a job.
type noJobHolds struct{}

func (noJobHolds) JobsChanged(marotte.ChatID) {}

// noAppViews names no app card, so every elicitation is a turn's.
type noAppViews struct{}

func (noAppViews) ViewCallFor(marotte.ChatID, string, string) (*marotte.MCPToolIdentity, ViewCallState) {
	return nil, ViewCallNone
}

var _ appViewCalls = noAppViews{}
