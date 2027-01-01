package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/cplieger/go/core/pathinside"
	"github.com/cplieger/marotte/internal/pathless"
)

// entryError names the refused entry by its place in key's list, never by its text: that can be a credential pasted into
// the wrong field.
func entryError(key string, at int, reason string) error {
	return fmt.Errorf("%s entry %d: %s", key, at+1, reason)
}

// repeats answers the first entry that is there twice.
func repeats(key string, entries []string) error {
	for i, entry := range entries {
		if first := slices.Index(entries[:i], entry); first >= 0 {
			return entryError(key, i, fmt.Sprintf("it repeats entry %d", first+1))
		}
	}
	return nil
}

// checkNewRoots refuses a folder that is not there or that opens does not show; one that went since it was saved does not
// hold the list up.
func checkNewRoots(stored []string, raw json.RawMessage, opens func(label, dir string) error) error {
	if err := checkBrowseRoots(KeyBrowseRoots, raw); err != nil {
		return err
	}
	dirs, _ := decode[[]string](raw)
	for i, dir := range dirs {
		if slices.Contains(stored, dir) {
			continue
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return entryError(KeyBrowseRoots, i, "marotte finds no folder there; mount it into the container first")
		}
		if opens == nil {
			continue
		}
		if err := opens(fmt.Sprintf("%s entry %d", KeyBrowseRoots, i+1), dir); err != nil {
			return err
		}
	}
	return nil
}

// AgentIgnoreFloor is sent to KAS whatever the user's list holds, so a trusted engine always
// enforces a root `.kiroignore`; an untrusted one enforces no ignore file.
const AgentIgnoreFloor = ".kiroignore"

// AgentIgnoreList is the list marotte sends KAS: AgentIgnoreFloor first, then the entries KAS would not skip.
func AgentIgnoreList(entries []string) []string {
	out := []string{AgentIgnoreFloor}
	for _, entry := range entries {
		if ignoreRefusal(entry) == "" && !slices.Contains(out, entry) {
			out = append(out, entry)
		}
	}
	return out
}

func checkIgnoreFiles(key string, raw json.RawMessage) error {
	entries, ok := decode[[]string](raw)
	if !ok {
		return fmt.Errorf("%s must be a list of ignore file names", key)
	}
	for i, entry := range entries {
		if reason := ignoreRefusal(entry); reason != "" {
			return entryError(key, i, reason)
		}
	}
	return repeats(key, entries)
}

// ignoreRefusal mirrors KAS's `Bvt` rule for rule: an entry KAS refuses is one it SKIPS, so accepting it would show an
// unenforced name as enforced. "" is no refusal.
func ignoreRefusal(entry string) string {
	switch {
	case entry == "":
		return "an entry cannot be empty"
	case entry != jsTrimmed(entry):
		return "leading or trailing whitespace"
	case entry == ".":
		return "it is not a filename"
	case strings.ContainsAny(entry, `/\`), strings.Contains(entry, ".."):
		return "name a file at the workspace root, not a path"
	case strings.ContainsAny(entry, "*?[]{}"):
		return "put a glob pattern inside an ignore file, not in this list"
	}
	return ""
}

// jsTrimmed trims the runes ECMAScript's String.prototype.trim removes, the set KAS's entry
// validator compares against. NOT strings.TrimSpace: U+FEFF is trimmed by JavaScript and not
// by Go (TrimSpace would admit an entry KAS skips); U+0085 is the reverse and is omitted.
func jsTrimmed(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		return strings.ContainsRune("\t\n\v\f\r \u00a0\ufeff\u2028\u2029", r) || unicode.Is(unicode.Zs, r)
	})
}

// AgentDirs names the two trees that decide which additional directories agents may reach:
// Workspace, which they reach already, and Config, marotte's config directory, which holds its
// secrets and which no additional directory may equal, sit inside or contain.
type AgentDirs struct {
	Workspace string
	Config    string
}

// checkFolders judges what the disk has no say in.
func checkFolders(key string, raw json.RawMessage) error {
	entries, ok := decode[[]string](raw)
	if !ok {
		return fmt.Errorf("%s must be a list of directory paths", key)
	}
	return repeats(key, entries)
}

// refusal is why entry is not granted, "" when it is: an absolute, clean path to an existing directory reached
// through no symbolic link, that neither equals, sits inside nor contains the workspace or the config
// directory. Requiring the canonical path is what keeps a symlink from redirecting a granted
// root onto a protected tree, and lets confinement compare names lexically.
func (d AgentDirs) refusal(entry string) string {
	switch {
	case entry == "":
		return "an entry cannot be empty"
	case !filepath.IsAbs(entry):
		return "give an absolute path"
	case filepath.Clean(entry) != entry:
		return "write it without a trailing slash, doubled slashes or . and .. parts"
	case entry == string(filepath.Separator):
		return "the filesystem root holds marotte's config directory"
	}
	if reason := d.overlap(entry); reason != "" {
		return reason
	}
	info, err := os.Stat(entry)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "no such directory"
	case err != nil:
		return pathless.Cause(err).Error()
	case !info.IsDir():
		return "not a directory"
	}
	resolved, err := filepath.EvalSymlinks(entry)
	switch {
	case err != nil:
		return pathless.Cause(err).Error()
	case resolved != entry:
		return "it is reached through a symbolic link; add the folder it points to instead"
	}
	return ""
}

// overlap compares entry with both protected trees as written and as resolved, so a
// protected tree reached through a symlink is still recognised.
func (d AgentDirs) overlap(entry string) string {
	for _, p := range []struct{ dir, name string }{
		{d.Config, "marotte's config directory, which holds its secrets"},
		{d.Workspace, "the workspace, which agents reach already"},
	} {
		for _, dir := range spellings(p.dir) {
			switch {
			case pathinside.Root(dir).Contains(entry):
				return "it is or lies inside " + p.name
			case pathinside.Root(entry).Contains(dir):
				return "it contains " + p.name
			}
		}
	}
	return ""
}

// spellings is dir as written and as resolved; an empty dir protects nothing.
func spellings(dir string) []string {
	if dir == "" {
		return nil
	}
	clean := filepath.Clean(dir)
	out := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != clean {
		out = append(out, resolved)
	}
	return out
}

// Assess splits entries into the ones granted now, in order, each with its place in entries (from 1), and the reason for
// each other one, keyed by the entry. No granted entry lies in another. Ask again at each use: a directory can change
// after it was added. refused is never nil.
func (d AgentDirs) Assess(entries []string) (granted []string, places []int, refused map[string]string) {
	refused = map[string]string{}
	for i, entry := range entries {
		if refused[entry] != "" || slices.Contains(granted, entry) {
			continue
		}
		reason := d.refusal(entry)
		for j, g := range granted {
			switch {
			case reason != "":
			case pathinside.Root(g).Contains(entry):
				reason = fmt.Sprintf("it lies inside entry %d, which is already granted", places[j])
			case pathinside.Root(entry).Contains(g):
				reason = fmt.Sprintf("it contains entry %d, which is already granted", places[j])
			}
		}
		if reason != "" {
			refused[entry] = reason
			continue
		}
		granted, places = append(granted, entry), append(places, i+1)
	}
	return granted, places, refused
}

// checkChange refuses raw in the place of the stored list when it holds an entry twice or one that is refused now and was
// not before. So a save never adds a refused entry or takes the grant from a kept one, and one refused today never blocks
// another change.
func (d AgentDirs) checkChange(stored []string, raw json.RawMessage) error {
	entries, _ := decode[[]string](raw)
	_, _, before := d.Assess(stored)
	_, _, refused := d.Assess(entries)
	for i, entry := range entries {
		if refused[entry] != "" && before[entry] == "" {
			return entryError(KeyAdditionalDirectories, i, refused[entry])
		}
	}
	return nil
}
