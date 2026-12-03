package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/cplieger/go/pathinside"
	"github.com/cplieger/marotte/internal/pathless"
)

// errAdditionalDirectory is the class of every refusal AgentDirs.checkEntry returns; each wraps it
// with the reason the user reads beside the field.
var errAdditionalDirectory = errors.New("invalid additional directory")

// entryRefusalError is why a list setting refuses one entry, worded without the entry: an error
// naming a value could carry a credential pasted into the wrong field. entryError says which entry.
type entryRefusalError struct {
	class  error
	reason string
}

func (e entryRefusalError) Error() string { return e.reason }
func (e entryRefusalError) Unwrap() error { return e.class }

func dirRefusal(format string, args ...any) error {
	return entryRefusalError{class: errAdditionalDirectory, reason: fmt.Sprintf(format, args...)}
}

// entryError names the refused entry by its one-based position in key's list.
func entryError(key string, pos int, err error) error {
	return fmt.Errorf("%s entry %d: %w", key, pos, err)
}

// AgentDirs names the two trees that decide which additional directories agents may reach:
// Workspace, which they reach already, and Config, marotte's config directory, which holds its
// secrets and which no additional directory may equal, sit inside or contain.
type AgentDirs struct {
	Workspace string
	Config    string
}

// checkEntry refuses an entry that is not an absolute, clean path to an existing directory reached
// through no symbolic link, or that equals, sits inside or contains the workspace or the config
// directory. Requiring the canonical path is what keeps a symlink from redirecting a granted
// root onto a protected tree, and lets confinement compare names lexically.
func (d AgentDirs) checkEntry(entry string) error {
	switch {
	case entry == "":
		return dirRefusal("an entry cannot be empty")
	case !filepath.IsAbs(entry):
		return dirRefusal("give an absolute path")
	case filepath.Clean(entry) != entry:
		return dirRefusal("write it without a trailing slash, doubled slashes or . and .. parts")
	case entry == string(filepath.Separator):
		return dirRefusal("the filesystem root holds marotte's config directory")
	}
	if err := d.checkOverlap(entry); err != nil {
		return err
	}
	info, err := os.Stat(entry)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return dirRefusal("no such directory")
	case err != nil:
		return dirRefusal("%v", pathless.Cause(err))
	case !info.IsDir():
		return dirRefusal("not a directory")
	}
	resolved, err := filepath.EvalSymlinks(entry)
	if err != nil {
		return dirRefusal("%v", pathless.Cause(err))
	}
	if resolved != entry {
		return dirRefusal("it is reached through a symbolic link; add the folder it points to instead")
	}
	return nil
}

// checkOverlap compares entry with both protected trees as written and as resolved, so a
// protected tree reached through a symlink is still recognised.
func (d AgentDirs) checkOverlap(entry string) error {
	for _, p := range []struct {
		dir, name string
	}{
		{d.Config, "marotte's config directory, which holds its secrets"},
		{d.Workspace, "the workspace, which agents reach already"},
	} {
		for _, dir := range spellings(p.dir) {
			switch {
			case pathinside.Root(dir).Contains(entry):
				return dirRefusal("it is or lies inside %s", p.name)
			case pathinside.Root(entry).Contains(dir):
				return dirRefusal("it contains %s", p.name)
			}
		}
	}
	return nil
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

// Assess splits entries into the ones granted today, in order and deduplicated, and the reason
// for each other one, keyed by the entry and worded without it (the UI shows it beside the entry). An
// entry is granted when checkEntry accepts it and it neither lies inside nor contains an entry
// granted before it, so granted entries never overlap. refused is never nil. A stored entry is
// assessed again on every read: config.json is hand-editable, and a directory can change after it
// was added.
func (d AgentDirs) Assess(entries []string) (granted []string, refused map[string]string) {
	granted, _, refused = d.assess(entries)
	return granted, refused
}

// assess is Assess that also answers each granted entry's one-based position in entries.
func (d AgentDirs) assess(entries []string) (granted []string, grantedAt []int, refused map[string]string) {
	refused = map[string]string{}
	for i, entry := range entries {
		if _, done := refused[entry]; done || slices.Contains(granted, entry) {
			continue
		}
		err := d.checkEntry(entry)
		if err == nil {
			err = overlapping(entry, granted, grantedAt)
		}
		if err != nil {
			refused[entry] = err.Error()
			continue
		}
		granted = append(granted, entry)
		grantedAt = append(grantedAt, i+1)
	}
	return granted, grantedAt, refused
}

// overlapping refuses entry when it lies inside or contains granted[j], named by its position
// grantedAt[j].
func overlapping(entry string, granted []string, grantedAt []int) error {
	for j, g := range granted {
		switch {
		case pathinside.Root(g).Contains(entry):
			return dirRefusal("it lies inside entry %d, which is already granted", grantedAt[j])
		case pathinside.Root(entry).Contains(g):
			return dirRefusal("it contains entry %d, which is already granted", grantedAt[j])
		}
	}
	return nil
}

// Granted is Assess over the list stored in config.json now. An unreadable config.json grants
// nothing and returns the read error.
func (d AgentDirs) Granted(ctx context.Context) (granted []string, refused map[string]string, err error) {
	entries, _, err := FieldStrict[[]string](ctx, d.Config, KeyAdditionalDirectories)
	if err != nil {
		return nil, nil, err
	}
	granted, refused = d.Assess(entries)
	return granted, refused, nil
}

// GrantedAt is Granted's granted entries, each with its one-based position in the stored list, so
// a message about one can name it by position instead of its path.
func (d AgentDirs) GrantedAt(ctx context.Context) (granted []string, positions []int, err error) {
	entries, _, err := FieldStrict[[]string](ctx, d.Config, KeyAdditionalDirectories)
	if err != nil {
		return nil, nil, err
	}
	granted, positions, _ = d.assess(entries)
	return granted, positions, nil
}

// validatePatch judges patch against stored, the document it is merged into. A patch without
// the key passes. Otherwise its additional_directories must be a list of strings naming no
// entry twice, and Assess over that list may refuse only entries it already refuses over the
// stored list; the first other refusal is returned with Assess's reason and the entry's position. So a write never
// adds a refused entry or takes the grant from a kept one, and one refused today never blocks
// removing or adding another. Run it under settings.Update's lock, so stored is what the patch
// replaces.
func (d AgentDirs) validatePatch(stored, patch map[string]json.RawMessage) error {
	raw, ok := patch[KeyAdditionalDirectories]
	if !ok {
		return nil
	}
	var entries []string
	if decodeInto(&entries, raw) != nil {
		return fmt.Errorf("%s must be a list of directory paths", KeyAdditionalDirectories)
	}
	for i, entry := range entries {
		if first := slices.Index(entries[:i], entry); first >= 0 {
			return entryError(KeyAdditionalDirectories, i+1, dirRefusal("it repeats entry %d", first+1))
		}
	}
	var before []string
	if storedRaw, ok := stored[KeyAdditionalDirectories]; ok && decodeInto(&before, storedRaw) != nil {
		before = nil
	}
	_, refusedBefore := d.Assess(before)
	_, refused := d.Assess(entries)
	for i, entry := range entries {
		reason, isRefused := refused[entry]
		if _, already := refusedBefore[entry]; isRefused && !already {
			return entryError(KeyAdditionalDirectories, i+1,
				entryRefusalError{class: errAdditionalDirectory, reason: reason})
		}
	}
	return nil
}
