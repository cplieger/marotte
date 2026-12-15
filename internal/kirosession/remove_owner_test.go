//go:build linux

package kirosession

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cplieger/go/kirocli"
)

func TestRemoveFinishedRun_LeavesAForeignRun(t *testing.T) {
	type remover func(r *Reaper) (RunRemoval, error)
	removers := map[string]remover{
		"remove": func(r *Reaper) (RunRemoval, error) {
			return r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})
		},
		"trim": func(r *Reaper) (RunRemoval, error) {
			return r.TrimRunSteps("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true, Bucket: "steps"})
		},
	}
	cases := []struct {
		name    string
		f       fixtureRun
		want    error
		inHome  bool
		ambig   bool
		noSteps bool
	}{
		{name: "another workspace with steps", f: fixtureRun{bucket: "b1", workspace: "/w2"}, want: ErrRunForeign},
		{name: "another workspace with no steps", f: fixtureRun{bucket: "b1", workspace: "/w2"}, want: ErrRunForeign, noSteps: true},
		{name: "another workspace spelled unclean", f: fixtureRun{bucket: "b1", workspace: "/ws2/"}, want: ErrRunForeign},
		{name: "a bucket run with no workspacePath", f: fixtureRun{bucket: "b1", workspace: omitted{}}, want: ErrRunAmbiguous, ambig: true},
		{name: "a relative workspacePath", f: fixtureRun{bucket: "b1", workspace: "ws"}, want: ErrRunAmbiguous, ambig: true},
		{name: "a workspacePath that is not a string", f: fixtureRun{bucket: "b1", workspace: 7}, want: ErrRunAmbiguous, ambig: true},
		{name: "a null workspacePath", f: fixtureRun{bucket: "b1", workspace: nullValue{}}, want: ErrRunAmbiguous, ambig: true},
		{name: "a work-dir run whose parent is in another home", f: fixtureRun{parent: "sess_elsewhere"}, want: ErrRunAmbiguous, ambig: true},
		{name: "a work-dir run with no parent", f: fixtureRun{}, want: ErrRunAmbiguous, ambig: true},
		{name: "a work-dir run naming another workspace", f: fixtureRun{parent: "sess_launch", workspace: "/w2"}, want: ErrRunForeign, inHome: true},
	}
	for _, tc := range cases {
		for verb, remove := range removers {
			t.Run(tc.name+" "+verb, func(t *testing.T) {
				home, sessions := store(t)
				work := t.TempDir()
				ws := testWorkspace
				if tc.f.bucket == "" {
					ws = work
				}
				if tc.inHome {
					makeSessionIn(t, sessions, "b0", "sess_launch", time.Hour, `{}`)
				}
				f := tc.f
				f.id, f.status, f.ended = "wf_a", "completed", longAgo
				if !tc.noSteps {
					f.steps = []string{"sess_s1"}
				}
				dir := writeRun(t, sessions, ws, f)

				got, err := remove(testReaper(t, sessions, ws))

				if !errors.Is(err, tc.want) {
					t.Fatalf("error = %v, want %v", err, tc.want)
				}
				var pe *PathError
				if tc.ambig && (!errors.As(err, &pe) || pe.Path != dir) {
					t.Errorf("error = %v, want a PathError naming %s", err, dir)
				}
				if tc.want == ErrRunForeign && got.Foreign != 1 {
					t.Errorf("Foreign = %d, want 1", got.Foreign)
				}
				if tc.ambig && got.Unproved != 1 {
					t.Errorf("Unproved = %d, want 1", got.Unproved)
				}
				if !exists(t, filepath.Join(dir, kirocli.RunStateName)) || exists(t, filepath.Join(dir, runClaimName)) {
					t.Error("the run's state was moved or a claim was left on it")
				}
				if !tc.noSteps && !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
					t.Error("the run's step folder was removed")
				}
				if !trashEmpty(t, home) {
					t.Error("the trash holds an entry for a run this workspace does not own")
				}
			})
		}
	}
}

// nullValue is fixtureRun.workspace's value for a JSON null workspacePath.
type nullValue struct{}

func (nullValue) MarshalJSON() ([]byte, error) { return []byte("null"), nil }

func TestRemoveFinishedRun_JudgesEveryLocation(t *testing.T) {
	type copyRun struct {
		workspace any
		status    string
		noState   bool
	}
	owned := func(status string) copyRun { return copyRun{status: status} }
	foreign := copyRun{workspace: "/w2", status: "completed"}
	cases := []struct {
		name       string
		want       error
		first      copyRun
		second     copyRun
		wantMoved  [2]bool
		wantSteps  int
		wantForgn  int
		wantUnprov int
	}{
		{name: "an owned live copy beside a foreign one", first: foreign, second: owned("running"), want: ErrRunNotFinished, wantForgn: 1},
		{name: "a foreign copy beside an owned live one", first: owned("running"), second: foreign, want: ErrRunNotFinished, wantForgn: 1},
		{name: "a finished copy beside a paused one", first: owned("failed"), second: owned("paused"), want: ErrRunNotFinished},
		{name: "a paused copy beside a finished one", first: owned("paused"), second: owned("failed"), want: ErrRunNotFinished},
		{name: "a finished copy beside a dir with no state", first: owned("failed"), second: copyRun{noState: true}, want: ErrRunUnproved, wantUnprov: 1},
		{name: "a dir with no state beside a finished copy", first: copyRun{noState: true}, second: owned("failed"), want: ErrRunUnproved, wantUnprov: 1},
		{name: "two finished owned copies both move", first: owned("failed"), second: owned("completed"), wantMoved: [2]bool{true, true}, wantSteps: 2},
		{name: "a finished owned copy moves and a foreign one stays", first: owned("completed"), second: foreign, wantMoved: [2]bool{true, false}, wantSteps: 1, wantForgn: 1},
		{name: "an owned copy whose workspacePath needs cleaning moves", first: copyRun{workspace: "/ws/./", status: "completed"}, second: owned("failed"), wantMoved: [2]bool{true, true}, wantSteps: 2},
		{name: "a foreign copy stays and a finished owned one moves", first: foreign, second: owned("completed"), wantMoved: [2]bool{false, true}, wantSteps: 1, wantForgn: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, sessions := store(t)
			var dirs [2]string
			for i, c := range []copyRun{tc.first, tc.second} {
				bucket := []string{"b1", "b2"}[i]
				step := []string{"sess_s1", "sess_s2"}[i]
				if c.noState {
					dirs[i] = runStateIn(filepath.Join(sessions, bucket), "wf_a")
					if err := os.MkdirAll(dirs[i], 0o755); err != nil {
						t.Fatal(err)
					}
					continue
				}
				dirs[i] = writeRun(t, sessions, testWorkspace, fixtureRun{
					id: "wf_a", bucket: bucket, status: c.status, ended: longAgo, workspace: c.workspace,
					steps: []string{step},
				})
			}

			got, err := testReaper(t, sessions, testWorkspace).RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

			if tc.want == nil && err != nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if got.Foreign != tc.wantForgn || got.Unproved != tc.wantUnprov {
				t.Errorf("Foreign, Unproved = %d, %d; want %d, %d", got.Foreign, got.Unproved, tc.wantForgn, tc.wantUnprov)
			}
			if tc.want == nil && got.Steps != tc.wantSteps {
				t.Errorf("Steps = %d, want %d", got.Steps, tc.wantSteps)
			}
			for i, d := range dirs {
				info, sErr := os.Lstat(d)
				present := sErr == nil && info.IsDir()
				if present == tc.wantMoved[i] {
					t.Errorf("copy %d at %s: present %v, want moved %v", i, d, present, tc.wantMoved[i])
				}
				if present && exists(t, filepath.Join(d, runClaimName)) {
					t.Errorf("copy %d kept a claim", i)
				}
			}
		})
	}
}

func TestRemoveFinishedRun_AWorkspaceChangeUnderTheClaimRefuses(t *testing.T) {
	cases := map[string]any{"another workspace": "/w2", "no workspacePath": omitted{}}
	for name, ws := range cases {
		t.Run(name, func(t *testing.T) {
			home, sessions := store(t)
			f := fixtureRun{id: "wf_a", bucket: "b1", status: "completed", ended: longAgo, steps: []string{"sess_s1"}}
			dir := writeRun(t, sessions, testWorkspace, f)
			r := testReaper(t, sessions, testWorkspace)
			r.hook = func(st removalStage) {
				if st == stageClaimed {
					g := f
					g.workspace = ws
					writeFile(t, filepath.Join(dir, kirocli.RunStateName), stateBody(g))
					setMtime(t, filepath.Join(dir, kirocli.RunStateName), longAgo)
				}
			}

			_, err := r.RemoveFinishedRun("wf_a", rAt(cutoff), RemoveOptions{ScanComplete: true})

			if !errors.Is(err, ErrRunAmbiguous) {
				t.Fatalf("error = %v, want ErrRunAmbiguous", err)
			}
			if !exists(t, filepath.Join(dir, kirocli.RunStateName)) || !exists(t, filepath.Join(sessions, "steps", "sess_s1")) {
				t.Error("the run or its step was moved")
			}
			if !exists(t, filepath.Join(dir, runClaimName)) {
				t.Error("the published claim was removed; it must stay until it lapses")
			}
			if !trashEmpty(t, home) {
				t.Error("the trash holds an entry")
			}
		})
	}
}
