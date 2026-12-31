package gitwatch

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/marotte/internal/rule"
)

func TestLook_AnIssueOpens(t *testing.T) {
	f := &fakeSite{issues: []forgeapi.Issue{issue(1, at(-time.Minute))}}
	w := watch(t, f, rule.KindIssueOpened, rule.GitTrigger{Authors: []string{"octocat"}})
	w.wants("the first look")
	stranger := issue(3, at(time.Minute))
	stranger.Author = "stranger"
	f.issues = append(f.issues, issue(2, at(time.Minute), "docs"), stranger)
	got := w.wants("one by a named account and one by a stranger", "2")
	for _, field := range []string{"pr_number", "draft", "source_branch", "label"} {
		if v, has := got[0].Fields[field]; has {
			t.Errorf("an issue's event has %s = %v", field, v)
		}
	}
	w.wants("told once")
}

func relabel(is []forgeapi.Issue, n int, changed time.Time, labels ...string) {
	i := slices.IndexFunc(is, func(i forgeapi.Issue) bool { return i.Ref.Number == n })
	is[i].Labels, is[i].UpdatedAt = issue(n, changed, labels...).Labels, changed
}

func TestLook_AnIssueGetsALabel(t *testing.T) {
	f := &fakeSite{issues: []forgeapi.Issue{issue(1, at(-90*24*time.Hour), "report"), issue(2, at(-90*24*time.Hour), "other")}}
	w := watch(t, f, rule.KindIssueLabeled, rule.GitTrigger{Label: "report"})
	w.wants("the first look, one has it for long")
	relabel(f.issues, 1, at(time.Minute), "report")
	relabel(f.issues, 2, at(time.Minute), "other", "Report")
	f.issues = append(f.issues, issue(3, at(time.Minute), "report"), issue(4, at(time.Minute), "reports"))
	got := w.wants("one that had it changed, one got it, one opened with it", "2", "3")
	if got[0].Fields["label"] != "report" || got[0].Fields["author"] != "octocat" {
		t.Errorf("fields %v, want the label and who opened it", got[0].Fields)
	}
	w.wants("told once")
	relabel(f.issues, 2, at(12*time.Minute), "other")
	w.wants("taken off")
	relabel(f.issues, 2, at(17*time.Minute), "other", "report")
	again := w.wants("and put on again", "2")
	if again[0].Fields["event_id"] == got[0].Fields["event_id"] {
		t.Error("both have one name, so the rule would tell the second one not")
	}
	kept := f.issues
	f.issues = nil
	w.wants("a quiet list")
	f.issues = kept
	w.wants("nothing is new because the list was quiet")
}

func TestLook_ALabelOnWhatIsClosed(t *testing.T) {
	f := &fakeSite{issues: []forgeapi.Issue{issue(1, at(-time.Hour)), issue(2, at(-time.Hour), "report")}}
	w := watch(t, f, rule.KindIssueLabeled, rule.GitTrigger{Label: "report"})
	w.wants("the first look")
	for i := range f.issues {
		f.issues[i].State = forgeapi.IssueStateClosed
		relabel(f.issues, i+1, at(time.Minute), "report")
	}
	w.wants("both closed, and the first got the label then")
	f.issues[0].State = forgeapi.IssueStateOpen
	relabel(f.issues, 1, at(7*time.Minute), "report")
	w.wants("opened again with the label", "1")
}

func TestLook_APullRequestGetsALabelAtAnOwner(t *testing.T) {
	f := &fakeSite{prs: []forgeapi.PullRequest{pr(7, at(-time.Hour))}}
	other := pr(7, at(-time.Hour))
	other.Repo.Selector, other.RepoForgeID, other.SourceBranch = "octocat/other", 2, ""
	f.prs = append(f.prs, other)
	w := watch(t, f, rule.KindPRLabeled, rule.GitTrigger{Owner: "octocat", Label: "ship"})
	w.wants("the first look")
	i := slices.IndexFunc(f.prs, func(p forgeapi.PullRequest) bool { return p.RepoForgeID == 2 })
	f.prs[i].Labels, f.prs[i].UpdatedAt = []forgeapi.Label{{Name: "ship"}}, at(time.Minute)
	got := w.wants("one of the two with this number", "7")
	if got[0].Fields["repo"] != "octocat/other" || got[0].Fields["target_branch"] != "main" {
		t.Errorf("fields %v, want the other repository and the branches read for it", got[0].Fields)
	}
}

func TestLook_MoreHaveTheLabelThanItCanNote(t *testing.T) {
	f := &fakeSite{}
	for n := range 3000 {
		f.issues = append(f.issues, issue(n+1, at(-time.Hour), "bug"))
	}
	w := watch(t, f, rule.KindIssueLabeled, rule.GitTrigger{Label: "bug"})
	if found, err := w.look(); err == nil {
		t.Errorf("look = a note of %d bytes, want the refusal: the card has to say it", len(found.Note))
	}
}

func TestLook_AReleaseComesOut(t *testing.T) {
	draft := release("v1.1.0", at(-10*24*time.Hour))
	draft.Draft, draft.PublishedAt = true, time.Time{}
	f := &fakeSite{rels: []forgeapi.Release{release("v1.0.0", at(-20*24*time.Hour)), draft, release("v1.0.1", at(-time.Minute))}}
	w := watch(t, f, rule.KindReleasePublished, rule.GitTrigger{})
	w.wants("the first look")
	early := release("v2.0.0-rc.1", at(time.Minute))
	early.Prerelease = true
	ahead := release("v3.0.0", at(time.Minute))
	ahead.PublishedAt = at(24 * time.Hour)
	back := release("v1.0.2", at(2*time.Minute))
	back.PublishedAt = at(-300 * 24 * time.Hour)
	f.rels = append(f.rels, early, ahead, back)
	w.wants("an early version, one dated ahead, and one a person dated back", "v1.0.2")
	i := slices.IndexFunc(f.rels, func(r forgeapi.Release) bool { return r.TagName == "v1.1.0" })
	f.rels[i].Draft, f.rels[i].PublishedAt = false, at(7*time.Minute)
	w.wants("a draft of ten days ago is published", "v1.1.0")
	i = slices.IndexFunc(f.rels, func(r forgeapi.Release) bool { return r.TagName == "v2.0.0-rc.1" })
	f.rels[i].Prerelease = false
	w.wants("an early version becomes the version", "v2.0.0-rc.1")
	w.now = at(25 * time.Hour)
	w.wants("the day of the one that was dated ahead", "v3.0.0")
	w.wants("nothing twice")
}

// Thirty newer ones stand before it, on pages of 25.
func TestLook_ADraftFarDownTheList(t *testing.T) {
	draft := release("v1.1.0", at(-90*24*time.Hour))
	draft.Draft = true
	f := &fakeSite{size: 25, rels: []forgeapi.Release{draft}}
	for n := range 30 {
		f.rels = append(f.rels, release(fmt.Sprintf("v2.%d.0", n), at(time.Duration(n-40)*24*time.Hour)))
	}
	w := watch(t, f, rule.KindReleasePublished, rule.GitTrigger{})
	w.wants("the first look")
	i := slices.IndexFunc(f.rels, func(r forgeapi.Release) bool { return r.TagName == "v1.1.0" })
	f.rels[i].Draft, f.rels[i].PublishedAt = false, at(time.Minute)
	w.wants("it is published", "v1.1.0")
}

// Forgejo gives a draft that comes out the time it was made.
func TestLook_ADraftThatKeepsItsTime(t *testing.T) {
	draft := release("v1.1.0", at(-10*24*time.Hour))
	draft.Draft = true
	f := &fakeSite{rels: []forgeapi.Release{draft}}
	w := watch(t, f, rule.KindReleasePublished, rule.GitTrigger{})
	w.wants("the first look")
	f.rels[0].Draft = false
	w.wants("it is published", "v1.1.0")
	w.wants("once")
}

func TestLook_AReleaseUnderTheSameTag(t *testing.T) {
	f := &fakeSite{rels: []forgeapi.Release{release("nightly", at(-24*time.Hour))}}
	w := watch(t, f, rule.KindReleasePublished, rule.GitTrigger{})
	w.wants("the first look")
	f.rels[0] = release("nightly", at(time.Minute))
	one := w.wants("it was removed and published again", "nightly")
	f.rels[0] = release("nightly", at(7*time.Minute))
	two := w.wants("and again", "nightly")
	if one[0].Fields["event_id"] == two[0].Fields["event_id"] {
		t.Error("both have one name, so the rule would tell the second one not")
	}
	w.wants("told once")
}

// Forgejo dates a release by its tag, which can be older than the last look.
func TestLook_AReleaseFromAnOldTag(t *testing.T) {
	f := &fakeSite{rels: []forgeapi.Release{release("v1.0.0", at(-24*time.Hour))}}
	w := watch(t, f, rule.KindReleasePublished, rule.GitTrigger{})
	w.wants("the first look")
	f.rels = append(f.rels, release("v0.9.0", at(-400*24*time.Hour)))
	w.wants("one made from a tag of long ago", "v0.9.0")
	kept := f.rels
	f.rels = nil
	w.wants("an empty list")
	f.rels = kept
	w.wants("nothing is new because the list was empty")
}

// GitHub lets a draft share the tag of one that is out.
func TestLook_ADraftWithTheTagOfAnother(t *testing.T) {
	draft := release("v1.0.0", at(2*time.Minute))
	draft.Draft = true
	f := &fakeSite{rels: []forgeapi.Release{draft}}
	w := watch(t, f, rule.KindReleasePublished, rule.GitTrigger{})
	w.wants("the first look")
	f.rels = append(f.rels, release("v1.0.0", at(time.Minute)))
	w.wants("the other one comes out below the draft", "v1.0.0")
}

// GitLab lets a person change the date of a release that is out.
func TestLook_AReleaseIsDatedAnew(t *testing.T) {
	f := &fakeSite{}
	w := watch(t, f, rule.KindReleasePublished, rule.GitTrigger{})
	w.wants("the first look")
	r := release("v1.0.0", at(time.Minute))
	r.Kind = forgeapi.ReleaseKindCurrent
	f.rels = append(f.rels, r)
	one := w.wants("it comes out", "v1.0.0")
	f.rels[0].PublishedAt = at(-24 * time.Hour)
	w.wants("a person dates it back")
	f.rels[0].CreatedAt = at(12 * time.Minute)
	f.rels[0].PublishedAt = at(time.Minute)
	two := w.wants("it was removed and made again with its first date", "v1.0.0")
	if one[0].Fields["event_id"] == two[0].Fields["event_id"] {
		t.Error("both have one name, so the rule would tell the second one not")
	}
}

func TestLook_ManyLongTags(t *testing.T) {
	f := &fakeSite{}
	for n := range releaseRows {
		f.rels = append(f.rels, release(fmt.Sprintf("%s-%d", strings.Repeat("a", 200), n), at(-time.Hour)))
	}
	w := watch(t, f, rule.KindReleasePublished, rule.GitTrigger{})
	w.wants("the first look")
	f.rels = append(f.rels, release("v1.0.0", at(time.Minute)))
	w.wants("one more", "v1.0.0")
}

// A draft at the very end keeps its place and its time when it comes out.
func TestLook_ADraftAtTheEndOfTheList(t *testing.T) {
	for _, newer := range []int{releaseRows - 1, releaseRows + 20} {
		f := &fakeSite{size: 30}
		for n := range newer {
			r := release(fmt.Sprintf("v1.%d.0", n), at(time.Duration(n-1000)*time.Hour))
			r.Draft = n == newer-releaseRows
			f.rels = append(f.rels, r)
		}
		draft := release("v0.1.0", at(-2000*time.Hour))
		draft.Draft = true
		f.rels = append(f.rels, draft)
		w := watch(t, f, rule.KindReleasePublished, rule.GitTrigger{})
		w.wants("the first look")
		want := "v0.1.0"
		if newer > releaseRows {
			want = fmt.Sprintf("v1.%d.0", newer-releaseRows)
		}
		for i := range f.rels {
			f.rels[i].Draft = f.rels[i].Draft && f.rels[i].TagName != want
		}
		w.wants("the last one it reads comes out", want)
	}
}

func TestLook_MoreReleasesThanItReads(t *testing.T) {
	f := &fakeSite{size: 50}
	for n := range releaseRows + 20 {
		f.rels = append(f.rels, release(fmt.Sprintf("v1.%d.0", n), at(time.Duration(n-1000)*time.Hour)))
	}
	w := watch(t, f, rule.KindReleasePublished, rule.GitTrigger{})
	w.wants("the first look")
	f.rels = slices.DeleteFunc(f.rels, func(r forgeapi.Release) bool { return r.TagName == "v1.119.0" })
	w.wants("the newest is removed, so an old one comes into sight")
	f.rels = append(f.rels, release("v1.50.1", at(-949*time.Hour-time.Minute)))
	w.wants("one from an old tag in between", "v1.50.1")
	f.rels = append(f.rels, release("v1.18.1", at(-981*time.Hour-time.Minute)))
	w.wants("one that stands below the newest hundred")
	w.wants("told once")
}

func TestLook_EarlyVersionsToo(t *testing.T) {
	f := &fakeSite{}
	w := watch(t, f, rule.KindReleasePublished, rule.GitTrigger{Prereleases: true})
	w.wants("the first look")
	early := release("v2.0.0-rc.1", at(time.Minute))
	early.Prerelease = true
	f.rels = append(f.rels, early)
	got := w.wants("an early version", "v2.0.0-rc.1")
	if got[0].Fields["prerelease"] != true {
		t.Errorf("fields %v, want it marked as early", got[0].Fields)
	}
	f.rels[0].Prerelease = false
	w.wants("which becomes the version, and was told")
}
