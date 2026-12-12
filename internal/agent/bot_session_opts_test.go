package agent

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

// botDoorOpts opens chat c1, written by write, through the chat door on a fresh or a resumed session, and returns
// what the door sent and the chat store's directory.
func botDoorOpts(t *testing.T, resumed bool, write func(c *marotte.Chat), opts ...Option) (*marotte.SessionOpts, string) {
	t.Helper()
	home := t.TempDir()
	testhome.Set(t, home)
	cs := newTestChatStore()
	h := newRuntimeOn(context.Background(), "/tmp/work", fakeEngineOf(func() engineSession { return newFakeBridge() }, nil), cs, opts...)
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	h.SetChatSteering(func(context.Context) []marotte.ClientSteeringDoc { return []marotte.ClientSteeringDoc{chatDoc} })
	_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "Weekly answers"
		if resumed {
			c.ACPSessionID = "sess_bot_resume"
		}
		write(c)
		return true
	})
	sb, err := h.coord.openReleased(t.Context(), "c1", "")
	if err != nil {
		t.Fatalf("open the chat: %v", err)
	}
	br, ok := unguarded(sb.session()).(*fakeBridge)
	if !ok {
		t.Fatalf("the chat's bridge is %T, want the fake", sb.session())
	}
	sent := br.lastSessionOpts()
	if sent == nil {
		t.Fatal("the session was never opened")
	}
	return sent, cs.Dir()
}

var chatDoc = marotte.ClientSteeringDoc{Name: "marotte", Inclusion: "always", Content: "chat steering"}

var doors = []struct {
	name    string
	resumed bool
}{{"a new session", false}, {"a loaded session", true}}

func TestChatSessionOpts_AStartedBotCarriesItsRoleSteeringAndMode(t *testing.T) {
	for _, door := range doors {
		t.Run(door.name, func(t *testing.T) {
			opts, chatsDir := botDoorOpts(t, door.resumed, func(c *marotte.Chat) {
				c.CurrentModeID = "kiro_spec"
				c.Bot = &marotte.Bot{Goal: "Answer the weekly questions.", Steering: "Answer in French.", StartedAt: 1, Memory: true}
			})
			if len(opts.CustomAgents) != 1 || opts.CustomAgents[0].ID != marotte.BotRoleID {
				t.Fatalf("CustomAgents = %+v, want the one Bot role", opts.CustomAgents)
			}
			memory := filepath.Join(chatsDir, "c1", "memory", "memory.md")
			rules := opts.CustomAgents[0].Permissions.Rules
			if last := rules[len(rules)-1]; last.Capability != "fs_write" || !slices.Equal(last.Match, []string{memory}) {
				t.Errorf("the role's last rule = %+v, want the write of %s in the chat's directory", last, memory)
			}
			want := []marotte.ClientSteeringDoc{chatDoc, {Name: "bot-steering", Inclusion: "always", Content: "Answer in French."}}
			if !slices.Equal(opts.Steering, want) {
				t.Errorf("Steering = %+v, want the chat steering then the Bot's %+v", opts.Steering, want)
			}
			if opts.Mode != marotte.BotRoleID {
				t.Errorf("Mode = %q, want %q whatever the record says", opts.Mode, marotte.BotRoleID)
			}
		})
	}
}

// TestChatSessionOpts_AStartedBotSendsMemoryOff pins that a started Bot's door sends KAS memory off whatever its own
// memory switch says, while a regular chat takes the device Memory choice.
func TestChatSessionOpts_AStartedBotSendsMemoryOff(t *testing.T) {
	for _, tc := range []struct {
		name       string
		bot        *marotte.Bot
		fromDevice bool
	}{
		{"a started Bot with memory on", &marotte.Bot{Goal: "Answer the weekly questions.", StartedAt: 1, Memory: true}, false},
		{"a started Bot with memory off", &marotte.Bot{Goal: "Answer the weekly questions.", StartedAt: 1}, false},
		{"a regular chat", nil, true},
	} {
		for _, door := range doors {
			t.Run(tc.name+" on "+door.name, func(t *testing.T) {
				opts, _ := botDoorOpts(t, door.resumed, func(c *marotte.Chat) { c.Bot = tc.bot })
				if opts.MemoryFromDevice != tc.fromDevice {
					t.Errorf("MemoryFromDevice = %v, want %v", opts.MemoryFromDevice, tc.fromDevice)
				}
			})
		}
	}
	t.Run("a Bot draft", func(t *testing.T) {
		h, _, _ := draftDoorRuntime(t, func(*marotte.Chat) {})
		draft := &marotte.Chat{Bot: &marotte.Bot{Goal: "Not started yet."}}
		if opts := h.chatSessionOpts(t.Context(), draft, &sessionAsk{}, nil); !opts.MemoryFromDevice {
			t.Error("a draft's door options send memory off, want the device choice")
		}
	})
}

func TestChatSessionOpts_ABotWithNoSteeringSendsOnlyTheChatSteering(t *testing.T) {
	opts, _ := botDoorOpts(t, false, func(c *marotte.Chat) {
		c.CurrentModeID = marotte.BotRoleID
		c.Bot = &marotte.Bot{Goal: "Answer the weekly questions.", StartedAt: 1}
	})
	if !slices.Equal(opts.Steering, []marotte.ClientSteeringDoc{chatDoc}) {
		t.Errorf("Steering = %+v, want only the chat steering", opts.Steering)
	}
	if len(opts.CustomAgents) != 1 {
		t.Errorf("CustomAgents = %+v, want the role", opts.CustomAgents)
	}
}

func TestChatSessionOpts_ARegularChatCarriesNoRole(t *testing.T) {
	for _, door := range doors {
		t.Run(door.name, func(t *testing.T) {
			opts, _ := botDoorOpts(t, door.resumed, func(c *marotte.Chat) { c.CurrentModeID = "kiro_spec" })
			if len(opts.CustomAgents) != 0 {
				t.Errorf("CustomAgents = %+v, want none", opts.CustomAgents)
			}
			if !slices.Equal(opts.Steering, []marotte.ClientSteeringDoc{chatDoc}) {
				t.Errorf("Steering = %+v, want only the chat steering", opts.Steering)
			}
			if opts.Mode != "kiro_spec" {
				t.Errorf("Mode = %q, want the record's", opts.Mode)
			}
		})
	}
}

// TestBotDoor_ADraftOpensNoSession pins that a draft has no session at all: the door's generation refuses it with 409
// bot_draft on its own record read, so no session/new or session/load reaches the engine.
func TestBotDoor_ADraftOpensNoSession(t *testing.T) {
	for _, door := range doors {
		t.Run(door.name, func(t *testing.T) {
			testhome.SetVar(t, "HOME", t.TempDir())
			cs := newTestChatStore()
			var spawned atomic.Int32
			h := newRuntimeOn(context.Background(), "/tmp/work", fakeEngineOf(func() engineSession {
				spawned.Add(1)
				return newFakeBridge()
			}, nil), cs)
			cs.wire(h)
			t.Cleanup(func() { shutdownHub(t, h) })
			_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
				c.Name = "New Bot"
				c.CurrentModeID = marotte.BotRoleID
				c.Bot = &marotte.Bot{Goal: "Not started yet."}
				if door.resumed {
					c.ACPSessionID = "sess_bot_resume"
				}
				return true
			})

			_, err := h.coord.openReleased(t.Context(), "c1", "")

			code, reason, _ := command.StatusOf(err)
			if code != http.StatusConflict || reason != "bot_draft" || !errors.Is(err, marotte.ErrBotDraft) {
				t.Errorf("open = %d %q %v, want 409 bot_draft wrapping ErrBotDraft", code, reason, err)
			}
			if got := spawned.Load(); got != 0 {
				t.Errorf("the engine was asked for %d session(s), want none", got)
			}
		})
	}
}

// draftDoorRuntime is a runtime over a store holding c1, written by write, whose engine counts the sessions asked for.
func draftDoorRuntime(t *testing.T, write func(c *marotte.Chat)) (*Runtime, *testChatStore, *atomic.Int32) {
	t.Helper()
	testhome.SetVar(t, "HOME", t.TempDir())
	cs := newTestChatStore()
	spawned := &atomic.Int32{}
	h := newRuntimeOn(context.Background(), "/tmp/work", fakeEngineOf(func() engineSession {
		spawned.Add(1)
		return newFakeBridge()
	}, nil), cs)
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	cs.seed(t, "c1", write)
	return h, cs, spawned
}

func TestBotDoor_AnUnreadableRecordAnswersUnavailableAndOpensNoSession(t *testing.T) {
	h, cs, spawned := draftDoorRuntime(t, func(c *marotte.Chat) {
		c.Name = "New Bot"
		c.CurrentModeID = marotte.BotRoleID
		c.Bot = &marotte.Bot{Goal: "Not started yet."}
	})
	if err := os.WriteFile(filepath.Join(cs.Dir(), "c1", "chat.json"), []byte("{"), 0o600); err != nil {
		t.Fatalf("Setup: malformed header: %v", err)
	}

	_, err := h.coord.openReleased(t.Context(), "c1", "")

	if code, _, _ := command.StatusOf(err); code != http.StatusServiceUnavailable {
		t.Errorf("open over an unreadable record = %d %v, want 503", code, err)
	}
	if got := spawned.Load(); got != 0 {
		t.Errorf("the engine was asked for %d session(s), want none", got)
	}
}

// TestChatSessionOpts_ARoleRecordThatIsNoStartedBotAsksForTheDefaultMode pins that only a started Bot's door asks for
// the role: a record naming it with no bot block, or a draft (whose record AdoptMode holds on the role), is sent no
// role, so its door asks for the default mode instead of one KAS never registered.
func TestChatSessionOpts_ARoleRecordThatIsNoStartedBotAsksForTheDefaultMode(t *testing.T) {
	for _, tc := range []struct {
		name string
		bot  *marotte.Bot
	}{
		{"a record with no bot block", nil},
	} {
		for _, door := range doors {
			t.Run(tc.name+" on "+door.name, func(t *testing.T) {
				opts, _ := botDoorOpts(t, door.resumed, func(c *marotte.Chat) {
					c.CurrentModeID = marotte.BotRoleID
					c.Bot = tc.bot
				})
				if len(opts.CustomAgents) != 0 {
					t.Errorf("CustomAgents = %+v, want none", opts.CustomAgents)
				}
				if opts.Mode != marotte.DefaultModeID {
					t.Errorf("Mode = %q, want %q", opts.Mode, marotte.DefaultModeID)
				}
			})
		}
	}
}

// TestChatSessionOpts_AStartedBotWithMemoryListsItsDirectory pins that the door lists the Bot's memory folder in the
// session's additionalDirectories after the granted ones, so KAS treats the memory file as in a root, never the chat's
// directory that holds its record and log, and no other chat's door lists it.
func TestChatSessionOpts_AStartedBotWithMemoryListsItsDirectory(t *testing.T) {
	for _, tc := range []struct {
		name    string
		bot     *marotte.Bot
		withDir bool
	}{
		{"a started Bot with memory on", &marotte.Bot{Goal: "Answer the weekly questions.", StartedAt: 1, Memory: true}, true},
		{"a started Bot with memory off", &marotte.Bot{Goal: "Answer the weekly questions.", StartedAt: 1}, false},
		{"a regular chat", nil, false},
	} {
		for _, door := range doors {
			t.Run(tc.name+" on "+door.name, func(t *testing.T) {
				f := newAgentRootsFixture(t)
				opts, chatsDir := botDoorOpts(t, door.resumed, func(c *marotte.Chat) { c.Bot = tc.bot }, WithConfigDir(f.config))
				want := []string{f.extra}
				if tc.withDir {
					want = append(want, filepath.Join(chatsDir, "c1", "memory"))
				}
				if !slices.Equal(opts.AdditionalDirectories, want) {
					t.Errorf("AdditionalDirectories = %v, want %v", opts.AdditionalDirectories, want)
				}
			})
		}
	}
}

// TestChatSessionOpts_ABotsShellGrantsFollowItsDoorsProfile pins that the role a Bot's door sends grants KAS's default
// shell list only when the door's own presets grant shell: the chat's security_profile when it has one, else the
// Settings profile.
func TestChatSessionOpts_ABotsShellGrantsFollowItsDoorsProfile(t *testing.T) {
	for _, tc := range []struct {
		name, settings, own string
		shell               bool
	}{
		{"its own Guarded profile", policyfile.ProfileTrusted, policyfile.ProfileGuarded, false},
		{"its own Read-only profile", policyfile.ProfileTrusted, policyfile.ProfileReadOnly, false},
		{"no profile of its own under Guarded Settings", policyfile.ProfileGuarded, "", false},
		{"its own Trusted profile under Guarded Settings", policyfile.ProfileGuarded, policyfile.ProfileTrusted, true},
		{"no profile of its own under Trusted Settings", policyfile.ProfileTrusted, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := t.TempDir()
			writeSetting(t, config, settings.KeySecurityProfile, tc.settings)
			opts, _ := botDoorOpts(t, false, func(c *marotte.Chat) {
				c.SecurityProfile = tc.own
				c.Bot = &marotte.Bot{Goal: "Answer the weekly questions.", StartedAt: 1}
			}, WithConfigDir(config))
			if len(opts.CustomAgents) != 1 {
				t.Fatalf("CustomAgents = %+v, want the role", opts.CustomAgents)
			}
			var shell []string
			for _, r := range opts.CustomAgents[0].Permissions.Rules {
				if r.Capability == "shell" {
					shell = append(shell, r.Match...)
				}
			}
			if got := slices.Contains(shell, "git status"); got != tc.shell || (!tc.shell && len(shell) != 0) {
				t.Errorf("the role's shell grants = %v, want git status granted: %v (and no shell rule when false)", shell, tc.shell)
			}
		})
	}
}
