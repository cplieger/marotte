package bridge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/signin"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

// catalogLine is one recorded frame offering the model select with the given option objects.
func catalogLine(options ...string) string {
	return `{"dir":"in","frame":{"result":{"configOptions":[{"id":"model","currentValue":"auto","options":[` +
		`{"value":"auto","name":"Auto","description":"Models chosen by task"},` + strings.Join(options, ",") + `]}]}}}`
}

const (
	acmeOption   = `{"value":"acme-large-2","name":"Acme Large 2","description":"[Internal] Acme Large 2"}`
	zenithOption = `{"value":"zenith-3.1","name":"Zenith 3.1","description":"Zenith 3.1 [Legacy]"}`
	// orbitOption's second id word and its description's vendor word appear nowhere else.
	orbitOption = `{"value":"acme-orbit-2","name":"Acme Orbit 2","description":"QuillSoft Acme Orbit 2"}`
	// mkOption's id has no word of three letters and its name only short or generic ones, so only
	// the whole id and the whole name can refuse a mention of it.
	mkOption = `{"value":"x9-2","name":"Mk 4 Beta","description":"Mk 4 Beta"}`
)

func TestScrubModels_rewrites(t *testing.T) {
	scrubbedOrbit := catalogLine(`{"value":"model-a","name":"Model A","description":"Model A"}`) + "\n"
	cases := []struct {
		name, in, want string
	}{
		{
			name: "stable letters across repeated catalogs with tags kept",
			in: catalogLine(acmeOption, zenithOption) + "\n" +
				catalogLine(zenithOption, acmeOption) + "\n" +
				`{"dir":"out","frame":{"params":{"configId":"model","value":"zenith-3.1"}}}` + "\n",
			want: catalogLine(
				`{"value":"model-a","name":"Model A","description":"[Internal] Model A"}`,
				`{"value":"model-b","name":"Model B","description":"[Legacy] Model B"}`,
			) + "\n" +
				catalogLine(
					`{"value":"model-b","name":"Model B","description":"[Legacy] Model B"}`,
					`{"value":"model-a","name":"Model A","description":"[Internal] Model A"}`,
				) + "\n" +
				`{"dir":"out","frame":{"params":{"configId":"model","value":"model-b"}}}` + "\n",
		},
		{
			name: "an id that is also the display name stays an id",
			in: catalogLine(`{"value":"acme-large-2","name":"acme-large-2","description":"Acme Large 2 model"}`) + "\n" +
				`{"dir":"out","frame":{"params":{"configId":"model","value":"acme-large-2"}}}` + "\n",
			want: catalogLine(`{"value":"model-a","name":"model-a","description":"Model A"}`) + "\n" +
				`{"dir":"out","frame":{"params":{"configId":"model","value":"model-a"}}}` + "\n",
		},
		{
			name: "escaped spelling of a value is replaced whole",
			in: catalogLine(`{"value":"acme-large-2","name":"Acme \u0026 Large","description":"Acme \u0026 Large"}`) + "\n" +
				`{"text":"\u0061cme-large-2"}` + "\n",
			want: catalogLine(`{"value":"model-a","name":"Model A","description":"Model A"}`) + "\n" + `{"text":"model-a"}` + "\n",
		},
		{
			name: "a string holding an id with a letter after it is left whole",
			in:   catalogLine(mkOption) + "\n" + `{"text":"x9-2b"}` + "\n",
			want: catalogLine(`{"value":"model-a","name":"Model A","description":"Model A"}`) + "\n" + `{"text":"x9-2b"}` + "\n",
		},
		{
			name: "empty description leaves other empty strings alone",
			in:   catalogLine(`{"value":"acme-large-2","name":"Acme Large 2","description":""}`) + "\n" + `{"note":""}` + "\n",
			want: catalogLine(`{"value":"model-a","name":"Model A","description":""}`) + "\n" + `{"note":""}` + "\n",
		},
		{
			name: "missing description leaves other empty strings alone",
			in:   catalogLine(`{"value":"acme-large-2","name":"Acme Large 2"}`) + "\n" + `{"note":""}` + "\n",
			want: catalogLine(`{"value":"model-a","name":"Model A"}`) + "\n" + `{"note":""}` + "\n",
		},
		{
			name: "empty name leaves other empty strings alone",
			in:   catalogLine(`{"value":"acme-large-2","name":"","description":"Acme Large 2"}`) + "\n" + `{"note":""}` + "\n",
			want: catalogLine(`{"value":"model-a","name":"","description":"Model A"}`) + "\n" + `{"note":""}` + "\n",
		},
		{
			name: "placeholder mention passes",
			in:   catalogLine(acmeOption) + "\n" + `{"text":"model-a answered"}` + "\n",
			want: catalogLine(`{"value":"model-a","name":"Model A","description":"[Internal] Model A"}`) + "\n" +
				`{"text":"model-a answered"}` + "\n",
		},
	}
	for _, text := range []string{
		"the pacmen ran", "orbital mechanics", "quillsofts", "the next coder", "a beta feature", "a preview build",
	} {
		line := `{"text":"` + text + `"}` + "\n"
		cases = append(cases, struct{ name, in, want string }{
			name: "a catalog word inside a longer word or a generic word passes: " + text,
			in:   catalogLine(`{"value":"acme-orbit-coder-next","name":"Acme Orbit Beta Preview","description":"QuillSoft Acme Orbit"}`) + "\n" + line,
			want: scrubbedOrbit + line,
		})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := scrubModels([]byte(tc.in))
			if err != nil {
				t.Fatalf("scrubModels: %v", err)
			}
			if string(got) != tc.want {
				t.Errorf("scrubModels =\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}

func TestScrubModels_refuses(t *testing.T) {
	cases := []struct{ name, option, text string }{
		{"whole id", mkOption, `switched to X9-2`},
		{"whole display name", mkOption, `asked MK 4 BETA again`},
		{"leading id word", orbitOption, `the acme reply was the placeholder`},
		{"later id word on its own", orbitOption, `Orbit answered`},
		{"id word with a digit after it", orbitOption, `Acme2 wrote it`},
		{"vendor word from the description", orbitOption, `QuillSoft published a note`},
		{"vendor word in another case", orbitOption, `quillsoft published a note`},
		{"id word after a JSON escape", orbitOption, `first line\norbit said`},
		{"id word in a path", orbitOption, `/work/orbit.txt`},
		{"id word in a key", orbitOption, `x","orbit":"y`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := catalogLine(tc.option) + "\n" + `{"text":"` + tc.text + `"}` + "\n"
			if out, err := scrubModels([]byte(in)); err == nil {
				t.Errorf("scrubModels returned no error, wrote\n%s", out)
			}
		})
	}
}

func TestModelLetters(t *testing.T) {
	for i, want := range map[int]string{0: "a", 1: "b", 25: "z", 26: "aa", 27: "ab", 701: "zz", 702: "aaa"} {
		if got := modelLetters(i); got != want {
			t.Errorf("modelLetters(%d) = %q, want %q", i, got, want)
		}
	}
}

// TestScrubModels_corpusIsScrubbed pins the committed corpus as already scrubbed: a second pass
// changes nothing and refuses nothing.
func TestScrubModels_corpusIsScrubbed(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join(corpusDir, "*.jsonl"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("glob %s: %v, %d files", corpusDir, err, len(paths))
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			in, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			out, err := scrubModels(in)
			if err != nil {
				t.Fatalf("scrubModels: %v", err)
			}
			if !bytes.Equal(out, in) {
				t.Error("scrubModels changed the committed file")
			}
		})
	}
}

// A title KAS cuts inside the temp root keeps a prefix no scrub replacement matches, so the capture refuses the temp
// root's top directory; a temp root under /tmp is what scrub writes, so it adds nothing to refuse.
func TestTempRootTop_NamesTheDirectoryACutPathLeaks(t *testing.T) {
	for _, tc := range []struct {
		dir, want string
		ok        bool
	}{
		{dir: "/data/heavy-tmp", want: "/data/", ok: true},
		{dir: "/var/folders/xy/T/", want: "/var/", ok: true},
		{dir: "/tmp", ok: false},
		{dir: "/tmp/build-1", ok: false},
		{dir: "/", ok: false},
	} {
		if got, ok := tempRootTop(tc.dir); got != tc.want || ok != tc.ok {
			t.Errorf("tempRootTop(%q) = %q, %v, want %q, %v", tc.dir, got, ok, tc.want, tc.ok)
		}
	}
}

// On a temp root under /var the guard refuses a cut scratch path there, but not the /var path notesBody plants on
// purpose, which the steer and delegate corpora quote.
func TestPublishable_TempRootUnderVar(t *testing.T) {
	const tempDir = "/var/folders/xy/T/"
	if _, err := publishable([]byte(`{"text":"The build cache lives in `+notesPath+`."}`+"\n"), tempDir, nil); err != nil {
		t.Errorf("publishable(planted notes path) = %v, want nil", err)
	}
	if _, err := publishable([]byte(`{"title":"/var/folders/x"}`+"\n"), tempDir, nil); err == nil || !strings.Contains(err.Error(), `"/var/"`) {
		t.Errorf("publishable(cut scratch path) = %v, want it refused for /var/", err)
	}
}

// KAS's editor-context methods pass, and a host path under /workspace/ beside them is still refused.
func TestPublishable_KASWorkspaceMethods(t *testing.T) {
	line := `{"method":"_kiro/workspace/active_file"}` + "\n" + `{"method":"_kiro/workspace/currently_open_files"}` + "\n"
	if _, err := publishable([]byte(line), "/tmp", nil); err != nil {
		t.Errorf("publishable(editor-context pulls) = %v, want nil", err)
	}
	if _, err := publishable([]byte(`{"method":"_kiro/workspace/active_file","path":"/workspace/x"}`+"\n"), "/tmp", nil); err == nil {
		t.Error("publishable passed a /workspace/ path beside an editor-context pull")
	}
}

// vaultRecord is a kiro record the kiro backend accepts, every value low-entropy filler.
func vaultRecord(access string, expiresIn time.Duration) map[string]string {
	return map[string]string{
		"startUrl":              "https://example-org.awsapps.com/start",
		"region":                "eu-west-1",
		"clientId":              "aaaa-client-id-aaaa",
		"clientSecret":          "bbbb-client-pass-bbbb-bbbb",
		"clientSecretExpiresAt": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339),
		"refreshToken":          "cccc-renew-value-cccc",
		"accessToken":           access,
		"expiresAt":             time.Now().Add(expiresIn).UTC().Format(time.RFC3339),
		"profileArn":            "arn:aws:codewhisperer:eu-west-1:000000000000:profile/EXAMPLE",
		"profileName":           "example-profile-name",
		"provider":              "Enterprise",
		"email":                 "capture@example.invalid",
	}
}

// savedMarotte is the config folder of a running marotte that is signed in with record, and its store.
func savedMarotte(t *testing.T, record map[string]string) (string, *store.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), dir, "test", signin.Part)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	saveRecord(t, db, record)
	return dir, db
}

func saveRecord(t *testing.T, db *store.DB, record map[string]string) {
	t.Helper()
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	testsupport.SaveSignIn(t, db, "kiro", string(raw), false)
}

// folderState is every file of dir with its mode and what it holds.
func folderState(t *testing.T, dir string) map[string]string {
	t.Helper()
	state := map[string]string{}
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		var data []byte
		if !d.IsDir() {
			data, err = os.ReadFile(path)
		}
		state[path] = fi.Mode().String() + " " + string(data)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return state
}

func answeredAccess(t *testing.T, result json.RawMessage) string {
	t.Helper()
	var a struct {
		AccessToken string `json:"accessToken"`
	}
	if err := json.Unmarshal(result, &a); err != nil {
		t.Fatalf("decode the answer: %v", err)
	}
	return a.AccessToken
}

// The capture answers from what is saved at each ask, so a renewal the running marotte saved reaches the next one, and
// that marotte's folder is as it was after every answer.
func TestCaptureSignIn_AnswersWhatIsSavedAtEachAsk(t *testing.T) {
	const first, renewed = "dddd-first-access-dddd", "eeee-renewed-access-eeee"
	dir, db := savedMarotte(t, vaultRecord(first, time.Hour))
	s, err := openCaptureSignIn(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, access := range []string{first, renewed} {
		saveRecord(t, db, vaultRecord(access, time.Hour))
		before := folderState(t, dir)
		result, rpcErr := s.answer(t.Context())
		if rpcErr != nil {
			t.Fatalf("answer refused: %s", rpcErr.Message)
		}
		if answeredAccess(t, result) != access {
			t.Errorf("the answer does not carry the access value saved at the ask")
		}
		if !maps.Equal(folderState(t, dir), before) {
			t.Error("answering changed marotte's folder")
		}
	}
}

// An expired record is refused with the backend's own refusal, never renewed and never served.
func TestCaptureSignIn_RefusesAnExpiredRecord(t *testing.T) {
	dir, _ := savedMarotte(t, vaultRecord("ffff-expired-access-ffff", -time.Minute))
	before := folderState(t, dir)
	s, err := openCaptureSignIn(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	result, rpcErr := s.answer(ctx)
	if rpcErr == nil || rpcErr.Code != -32000 || result != nil {
		t.Errorf("answer = %d result bytes, error %v; want no result and the -32000 refusal", len(result), rpcErr)
	}
	if !maps.Equal(folderState(t, dir), before) {
		t.Error("refusing changed marotte's folder")
	}
}

func TestOpenCaptureSignIn_RefusesAnotherFolder(t *testing.T) {
	dir, _ := savedMarotte(t, vaultRecord("jjjj-access-jjjj", time.Hour))
	t.Chdir(filepath.Dir(dir))
	for _, path := range []string{filepath.Base(dir), filepath.Join(dir, setupDB), t.TempDir()} {
		if _, err := openCaptureSignIn(path); err == nil {
			t.Errorf("openCaptureSignIn(%q) = nil error, want a refusal", path)
		}
	}
}

// Every value of the vault's record that names the account or grants access is refused wherever a capture holds
// it, whatever its length, and the refusal never quotes it; the region and the provider class pass, whatever theirs.
func TestPublishable_RefusesEverySignInValue(t *testing.T) {
	long := vaultRecord("gggg-held-access-gggg", time.Hour)
	long["region"], long["profileName"] = "ap-southeast-1", "sbx"
	for name, record := range map[string]map[string]string{
		"filler":                     vaultRecord("gggg-held-access-gggg", time.Hour),
		"long region, short profile": long,
	} {
		t.Run(name, func(t *testing.T) {
			dir, _ := savedMarotte(t, record)
			s, err := openCaptureSignIn(dir)
			if err == nil {
				err = s.read()
			}
			if err != nil {
				t.Fatal(err)
			}
			values := s.heldValues()
			for _, field := range []string{"accessToken", "refreshToken", "clientId", "clientSecret", "profileArn", "profileName", "startUrl", "email"} {
				v := record[field]
				line := `{"dir":"in","frame":{"text":"seen ` + v + ` here"}}` + "\n"
				_, err := publishable([]byte(line), "/tmp", values)
				if err == nil {
					t.Errorf("publishable passed a capture holding the record's %s", field)
				} else if strings.Contains(err.Error(), v) {
					t.Errorf("the refusal quotes the record's %s", field)
				}
			}
			for _, field := range []string{"region", "provider"} {
				line := `{"dir":"in","frame":{"text":"seen ` + record[field] + ` here"}}` + "\n"
				if _, err := publishable([]byte(line), "/tmp", values); err != nil {
					t.Errorf("publishable refused the record's %s, a word a capture carries: %v", field, err)
				}
			}
		})
	}
}

// Go's encoder escapes & in a recorded frame, so a value holding one is refused in that form too.
func TestRefuseSignInValues_EscapedForm(t *testing.T) {
	if err := refuseSignInValues([]byte(`{"text":"iiii\u0026iiii-iiii"}`), [][]byte{[]byte("iiii&iiii-iiii")}); err == nil {
		t.Error("refuseSignInValues passed the escaped form of a held value")
	}
}

// A credential marker's refusal names its offset, never the bytes beside it.
func TestPublishable_CredentialMarkerQuotesNothing(t *testing.T) {
	const beside = "hhhh-beside-marker-hhhh"
	for _, line := range []string{
		`{"result":{"accessToken":"` + beside + `"}}`,
		`{"method":"_kiro/auth/getAccessToken","params":{"x":"` + beside + `"}}`,
	} {
		_, err := publishable([]byte(line+"\n"), "/tmp", nil)
		if err == nil || strings.Contains(err.Error(), beside) {
			t.Errorf("publishable(%s) = %v, want a refusal that quotes nothing beside the marker", line, err)
		}
	}
}

// TestCaptureCorpus_HoldsNoSignInValue checks every committed capture against the vault MAROTTE_CAPTURE_SIGNIN names:
// none holds a value of its record. It needs that vault, so it skips without it.
func TestCaptureCorpus_HoldsNoSignInValue(t *testing.T) {
	dir := os.Getenv(captureSignInEnv)
	if dir == "" {
		t.Skip(captureSignInEnv + " names no marotte sign-in vault to check the committed captures against")
	}
	s, err := openCaptureSignIn(dir)
	if err == nil {
		err = s.read()
	}
	if err != nil {
		t.Fatal(err)
	}
	values := s.heldValues()
	if len(values) == 0 {
		t.Fatalf("the vault %s names holds no kiro record", captureSignInEnv)
	}
	var files []string
	for _, pattern := range []string{filepath.Join(corpusDir, "*"), modelFallbackFixture, filepath.Join(probeDir, "*")} {
		matched, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, matched...)
	}
	if !slices.Contains(files, modelFallbackFixture) || len(files) < 3 {
		t.Fatalf("found %d committed captures, want the corpus, the model fallback view and the probes", len(files))
	}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := refuseSignInValues(raw, values); err != nil {
			t.Errorf("%s %v", file, err)
		}
	}
}
