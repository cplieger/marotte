package agent

import (
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/specapproval"
	"github.com/cplieger/marotte/internal/tabs"
)

func (rt *Runtime) registerCommandHandlers() {
	rt.membership = command.RegisterDefaults(rt.dispatcher, &command.Roles{
		Bridges:      bridgeRole{coord: rt.coord},
		Loader:       rt.coord,
		Chats:        rt.chatStore,
		Sessions:     rt.chatStore,
		Bus:          rt.bus,
		Tabs:         tabSetOrNil(rt.tabs),
		Notices:      noticeRole{push: rt.push, coord: rt.coord},
		Runs:         rt.runs,
		RunCutter:    rt.runs,
		BotRuns:      rt.runs,
		BotAgents:    botAgentRole{rt: rt},
		PendingAsks:  rt.bus,
		Effort:       rt.coord,
		Modes:        rt.coord,
		Teardown:     rt,
		Impact:       rt,
		Perms:        rt.bus,
		ProfileMoves: rt,
		Terminals:    rt.agentTerms,
		Stops:        rt,
		Workspace: command.Workspace{
			Terminal:  rt.shellMgr,
			EnvAllow:  rt.agentTerms.envAllow,
			Dir:       rt.lifecycle.workDir,
			ConfigDir: rt.lifecycle.configDir,
			// Composer uploads land beside the workspace, so attachment confinement needs this second root.
			UploadsDir: marotte.DefaultUploadDir,
			Sensitive:  &rt.lifecycle.sensitive,
		},
		Lifecycle:      rt.lifecycle,
		AnswerBudget:   rt.lifecycle.answerBudget,
		Admission:      rt,
		TurnOutcome:    rt,
		Steers:         rt.steerLedger,
		Run:            rt,
		SteerQueue:     rt.steerQueue,
		SteerJobs:      rt.steerQueue,
		Status:         rt,
		Compactor:      rt,
		ContextEditor:  rt,
		SummaryStreaks: rt.translator,
		SignIn:         rt,
		SendGate:       rt.coord,
		StopNotes:      rt,
		Renamer:        rt,
		BotReloads:     rt,
		Models:         rt,
		Messaging:      rt,
		BotPaths:       rt.coord.botPaths,
		SpecApprovals:  specApprovalsOrNil(rt.specApprovals),
		Tangents:       rt,
		Conversations:  rt,
		DefaultModel:   rt.config.defaultModel,
	})

	rt.dispatcher.RegisterBotWriteChange(marotte.CmdSwitchModel, rt.cmdSwitchModel)
}

func tabSetOrNil(st *tabs.Store) command.TabSet {
	if st == nil {
		return nil
	}
	return st
}

// specApprovalsOrNil keeps a nil store a nil interface, or the handler's unavailable branch nil-derefs.
func specApprovalsOrNil(st *specapproval.Store) command.SpecApprovals {
	if st == nil {
		return nil
	}
	return st
}

// Membership returns the coordinator over the chat store and open-tab set, for retention.
func (rt *Runtime) Membership() *command.Membership { return rt.membership }
