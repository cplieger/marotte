package forges

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/cplieger/marotte/internal/testsupport/testhome"
)

// The host's lines go, with and without a slash at the end, the others stay, and no file is made where none was.
func TestScrubCleartext(t *testing.T) {
	cases := []struct {
		name     string
		seed     string // "" = no file
		host     string
		want     string // expected content after scrub; "" = file absent
		wantGone bool
	}{
		{
			name: "removes host lines, keeps others",
			seed: "https://oauth2:tok@gitea.example.com/\nhttps://u:t@other.example/\n",
			host: "gitea.example.com",
			want: "https://u:t@other.example/\n",
		},
		{
			name: "matches authority without trailing slash",
			seed: "https://oauth2:tok@gitea.example.com\nhttps://u:t@other.example/\n",
			host: "gitea.example.com",
			want: "https://u:t@other.example/\n",
		},
		{
			name: "a site with a port, over plain http too",
			seed: "http://oauth2:tok@gitea.example.com:3000/\nhttps://oauth2:tok@gitea.example.com/\n",
			host: "gitea.example.com:3000",
			want: "https://oauth2:tok@gitea.example.com/\n",
		},
		{
			name: "no matching line leaves the file byte-identical",
			seed: "https://u:t@other.example/\n",
			host: "gitea.example.com",
			want: "https://u:t@other.example/\n",
		},
		{
			name:     "missing file is a no-op",
			seed:     "",
			host:     "gitea.example.com",
			wantGone: true,
		},
		{
			name: "host that is a suffix of another host does not match it",
			seed: "https://u:t@notgitea.example.com/\n",
			host: "gitea.example.com",
			want: "https://u:t@notgitea.example.com/\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			testhome.SetVar(t, "HOME", home)
			credFile := filepath.Join(home, ".git-credentials")
			own := filepath.Join(home, ".config", "git", "credentials")
			writeFixture(t, own, "https://me:own@"+tc.host+"\n")
			if tc.seed != "" {
				if err := os.WriteFile(credFile, []byte(tc.seed), 0o600); err != nil {
					t.Fatalf("seed: %v", err)
				}
			}
			scrubCleartext(t.Context(), tc.host)
			if got := fileBytes(t, own); got != "https://me:own@"+tc.host+"\n" {
				t.Errorf("a store of the person's own = %q, want it left alone", got)
			}
			data, err := os.ReadFile(credFile)
			if tc.wantGone {
				if err == nil {
					t.Errorf("file should be gone, has %q", data)
				}
				return
			}
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if string(data) != tc.want {
				t.Errorf("content = %q, want %q", data, tc.want)
			}
		})
	}
}

// Two sign-outs at once each change the file as it is, so no token that one of them took out comes back.
func TestScrubCleartext_TwoAtOnceBringNothingBack(t *testing.T) {
	home := t.TempDir()
	testhome.SetVar(t, "HOME", home)
	file := filepath.Join(home, ".git-credentials")
	const kept = "https://u:t@kept.test\n"
	hosts := []string{"one.test", "two.test", "three.test", "four.test"}
	seed := kept
	for _, h := range hosts {
		seed += "https://u:t@" + h + "\n"
	}
	writeFixture(t, file, seed)
	var wg sync.WaitGroup
	for _, h := range hosts {
		wg.Go(func() { scrubCleartext(t.Context(), h) })
	}
	wg.Wait()
	if got := fileBytes(t, file); got != kept {
		t.Errorf("after four sign-outs at once the file is %q, want %q", got, kept)
	}
}
