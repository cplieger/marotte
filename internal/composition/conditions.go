package composition

import (
	"context"
	"os"

	"github.com/cplieger/go/health/v2"
	"github.com/cplieger/marotte/internal/conditions"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/obs"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/workspace"
)

// ownFolders are the folders marotte writes in. The workspace is none: there the agents write, and whoever mounts it
// read-only means it.
func ownFolders(cfg *Config) []conditions.Folder {
	all := []conditions.Folder{
		{ID: "config", Path: cfg.ConfigDir},
		{ID: "home", Path: os.Getenv("HOME")},
		{ID: "kiro_home", Path: workspace.KiroHome()},
		{ID: "uploads", Path: marotte.DefaultUploadDir},
	}
	if dir, err := cfg.Tools.use(); err == nil && dir != "" {
		all = append(all, conditions.Folder{ID: "tools", Path: dir})
	}
	return all
}

// isShut says that a file of db does not open, which err knows, for another reason than a loss. That has a condition.
func isShut(db *store.DB, err func() error) func() bool {
	return func() bool { return err() != nil && !db.Lost() }
}

// watchConditions looks at all that can be wrong with marotte once, and returns what goes on looking. The page is told of
// each change.
func watchConditions(ctx context.Context, cfg *Config, db *store.DB, backups *chatBackups, own *ownLoops, tell func(context.Context, marotte.ServerEvent)) *conditions.Watch {
	folders := ownFolders(cfg)
	w := conditions.NewWatch(
		func(ctx context.Context) {
			tell(ctx, marotte.NewEvent(marotte.EventConditionsChanged, "", marotte.ConditionsChangedPayload{}))
		},
		db.Conditions, db.Keys().Conditions, db.Setup().Unconfirmed, backups.wrong, conditions.Folders(folders...), own.wrong,
	)
	ids := map[string][]string{conditions.SubjectFile: db.Files()}
	for _, f := range folders {
		ids[conditions.SubjectFolder] = append(ids[conditions.SubjectFolder], f.ID)
	}
	for _, j := range ownJobs {
		ids[conditions.SubjectLoop] = append(ids[conditions.SubjectLoop], j.id)
	}
	obs.ReadConditions(func(context.Context) ([]health.Condition, map[string][]string, error) { return own.now(w), ids, nil })
	w.Again(ctx)
	return w
}
