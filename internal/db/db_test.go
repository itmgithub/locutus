package db

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// TestUpgradeFromV10 opens a database as v1.0 left it (only the first
// migration applied, with data) and checks that it is brought up to date.
func TestUpgradeFromV10(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locutus.db")
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		migrations[0],
		`CREATE TABLE schema_version (version INTEGER NOT NULL)`,
		`INSERT INTO schema_version (version) VALUES (1)`,
		`INSERT INTO systems (name, kind, location, created_at) VALUES ('repo', 'repository', 'local', 1)`,
		`INSERT INTO backup_plans (system_id, enabled) VALUES (1, 1)`,
		`INSERT INTO jobs (system_id, kind, trigger, status, started_at) VALUES (1, 'backup', 'manual', 'success', 1)`,
		`INSERT INTO users (id, username, role, created_at) VALUES (1, 'b', 'backupper', 1), (2, 'r', 'restorer', 1)`,
		`INSERT INTO system_users (system_id, user_id) VALUES (1, 1), (1, 2)`,
	} {
		if _, err := old.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	old.Close()

	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	var version int
	database.QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&version)
	if version != len(migrations) {
		t.Errorf("schema version %d, want %d", version, len(migrations))
	}
	var jobEmail, backupEmail, pruneEmail string
	if err := database.QueryRow(`SELECT notify_email FROM jobs`).Scan(&jobEmail); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow(`SELECT backup_email, prune_email FROM backup_plans`).Scan(&backupEmail, &pruneEmail); err != nil {
		t.Fatal(err)
	}
	if jobEmail != "" || backupEmail != "" || pruneEmail != "" {
		t.Errorf("unexpected defaults %q %q %q", jobEmail, backupEmail, pruneEmail)
	}

	// Repositories from before v1.3 keep access to unencrypted and relocated
	// repositories; new ones start without.
	var unencrypted, relocated bool
	if err := database.QueryRow(`SELECT allow_unencrypted, allow_relocated FROM systems WHERE name = 'repo'`).Scan(&unencrypted, &relocated); err != nil {
		t.Fatal(err)
	}
	if !unencrypted || !relocated {
		t.Errorf("existing repository: allow_unencrypted %v, allow_relocated %v, want both true", unencrypted, relocated)
	}
	if _, err := database.Exec(`INSERT INTO systems (name, kind, location, created_at) VALUES ('new', 'repository', 'local', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRow(`SELECT allow_unencrypted, allow_relocated FROM systems WHERE name = 'new'`).Scan(&unencrypted, &relocated); err != nil {
		t.Fatal(err)
	}
	if unencrypted || relocated {
		t.Errorf("new repository: allow_unencrypted %v, allow_relocated %v, want both false", unencrypted, relocated)
	}

	// Before v1.5 a backupper could also restore: that is now a role of its
	// own. Users keep their assigned systems.
	for id, want := range map[int]string{1: "backup_restorer", 2: "restorer"} {
		var role string
		if err := database.QueryRow(`SELECT u.role FROM users u JOIN system_users s ON s.user_id = u.id WHERE u.id = ?`, id).Scan(&role); err != nil {
			t.Fatal(err)
		}
		if role != want {
			t.Errorf("role of user %d = %q, want %q", id, role, want)
		}
	}

	// v1.5 replaces the kind of jobs: the history is kept and diffs are allowed.
	var kind, status, base string
	if err := database.QueryRow(`SELECT kind, status, base_archive FROM jobs WHERE id = 1`).Scan(&kind, &status, &base); err != nil {
		t.Fatal(err)
	}
	if kind != "backup" || status != "success" || base != "" {
		t.Errorf("job after the upgrade: %q %q %q", kind, status, base)
	}
	if _, err := database.Exec(`INSERT INTO jobs (system_id, kind, trigger, status, started_at) VALUES (1, 'diff', 'manual', 'success', 1)`); err != nil {
		t.Errorf("diff job: %v", err)
	}
	var diffEnabled, restoreEnabled bool
	if err := database.QueryRow(`SELECT diff_enabled, restore_enabled FROM backup_plans`).Scan(&diffEnabled, &restoreEnabled); err != nil {
		t.Fatal(err)
	}
	if diffEnabled || restoreEnabled {
		t.Errorf("after the upgrade diff %v and restore %v are enabled", diffEnabled, restoreEnabled)
	}

	// Opening again changes nothing.
	database.Close()
	if database, err = Open(path); err != nil {
		t.Fatal(err)
	}
}
