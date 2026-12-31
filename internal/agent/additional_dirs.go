package agent

import (
	"log/slog"
	"path/filepath"

	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/workspace"
)

func (lt *lifetime) agentDirs() settings.AgentDirs {
	return settings.AgentDirs{Workspace: lt.workDir, Config: lt.configDir}
}

// grantedDirs is the additional directories agents may reach at this moment, read per call so a
// removal revokes access at once.
func (lt *lifetime) grantedDirs() []string {
	granted, _, _ := lt.agentDirs().Assess(lt.settings.Now().AdditionalDirectories)
	return granted
}

// sessionDirs is the directories a session door grants from entries, the stored list, logging each it does not grant.
func (lt *lifetime) sessionDirs(entries []string) []string {
	granted, _, refused := lt.agentDirs().Assess(entries)
	for i, entry := range entries {
		if reason, ok := refused[entry]; ok {
			slog.Warn("additional directory not granted to agents", "key", settings.KeyAdditionalDirectories,
				"entry", i+1, "error", logsafe.Field(reason))
		}
	}
	return granted
}

// resolveCwd is a shell command's working directory: p resolved into the workspace or a granted
// additional directory, symlinks followed. A verdict only, since the kernel resolves the path
// again at chdir.
func (lt *lifetime) resolveCwd(p string) (string, error) {
	root, rel, err := workspace.ConfineAnyAbs(append([]string{lt.workDir}, lt.grantedDirs()...), p)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, rel), nil
}
