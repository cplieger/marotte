package composition

import (
	"context"
	"testing"

	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/go/sqlitestore/storetest"
)

// Which columns are secret decides what a backup leaves out, and whether a new key may take the place of a lost one.
func TestSetupParts(t *testing.T) {
	for _, p := range setupParts {
		storetest.Rules(t, p)
	}
	db := storetest.DB(t, setupParts...)
	err := db.Save(t.Context(), func(ctx context.Context, tx *sqlitestore.Tx) error {
		_, err := tx.ExecContext(ctx, `
insert into settings_sections values ('chats', '{"chat_retention_days": 30}', 'tag', '', '', 'page', 1, null);
insert into settings_changes values (1, 1, 'page', 'chats', '["chat_retention_days"]');
insert into settings_secrets values ('chats', 'none', 1, 'sealed', 1);
insert into settingsapi_confirmed values('deletes', 1, 'page', 1, '');
insert into settingsapi_waits values('trusts', 1);
insert into settingsapi_shorter values('chats', 1, 0);
insert into remembered values ('theme', '"dark"');
insert into forge_connections values ('github:a', '{}', 'sealed', 1, 'sealed');
insert into spec_approvals values ('specs/a', 'design', 'h', 1, 'ada');
insert into retention_clock values (1, 1, 1);
insert into kiro_sign_ins values ('kiro', 0, 'sealed');
insert into kiro_api_keys values ('kiro', 'sealed');
insert into tool_secrets values ('kiro.mcp.a.tokens', 'sealed');
insert into push_key values (1, 'sealed');
insert into push_devices values ('a', 'sealed');`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	storetest.Schema(t, db, "testdata/marotte-schema.sql")
	storetest.Backup(t, db, "testdata/marotte-backup.txt")
}
