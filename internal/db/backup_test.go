package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// oldDatabase creates a database with the first n migrations and one user.
func oldDatabase(t *testing.T, path string, n int) {
	t.Helper()
	old, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	run := func(q string, args ...any) {
		if _, err := old.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	run(`CREATE TABLE schema_version (version INTEGER NOT NULL)`)
	for i := 0; i < n; i++ {
		run(migrations[i])
		run(`INSERT INTO schema_version (version) VALUES (?)`, i+1)
	}
	run(`INSERT INTO users (username, role, created_at) VALUES ('b', 'backupper', 1)`)
}

// role returns the role of the user in the database file at path.
func role(t *testing.T, path string) string {
	t.Helper()
	database, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	var r string
	if err := database.QueryRow(`SELECT role FROM users`).Scan(&r); err != nil {
		t.Fatal(err)
	}
	return r
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestBackupBeforeUpgrade(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "locutus.db")
	saved := filepath.Join(dir, "locutus-backup-v1.4.db")
	older := filepath.Join(dir, "locutus-backup-v1.2.db")
	own := filepath.Join(dir, "locutus-backup-v1.2-mine.db")
	for _, p := range []string{saved, older, own} { // saved: from an earlier attempt
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldDatabase(t, path, 5)
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	database.Close()

	if r := role(t, path); r != "backup_restorer" {
		t.Errorf("role after the upgrade: %q", r)
	}
	if r := role(t, saved); r != "backupper" {
		t.Errorf("role in the backup: %q", r)
	}
	if fi, err := os.Stat(saved); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("backup: %v %v", fi.Mode(), err)
	}
	if exists(older) || !exists(own) || exists(saved+".tmp") {
		t.Errorf("older backup %v (want false), own copy %v (want true), temporary file %v (want false)",
			exists(older), exists(own), exists(saved+".tmp"))
	}

	// A start without changes to the schema leaves the backup alone.
	before, _ := os.ReadFile(saved)
	if database, err = Open(path); err != nil {
		t.Fatal(err)
	}
	var v string
	if err := database.QueryRow(`SELECT value FROM settings WHERE key = ?`, versionKey).Scan(&v); err != nil || !versionName.MatchString(v) {
		t.Errorf("recorded version %q, %v", v, err)
	}
	database.Close()
	if after, _ := os.ReadFile(saved); string(after) != string(before) {
		t.Error("the backup was changed by a start without an upgrade")
	}

	// Putting the backup back and upgrading again works.
	data, _ := os.ReadFile(saved)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if database, err = Open(path); err != nil {
		t.Fatal(err)
	}
	database.Close()
	if r := role(t, path); r != "backup_restorer" {
		t.Errorf("role after the second upgrade: %q", r)
	}
}

func TestNoUpgradeWithoutBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "locutus.db")
	oldDatabase(t, path, 5)
	// A directory that is not empty cannot be replaced by the backup.
	if err := os.MkdirAll(filepath.Join(dir, "locutus-backup-v1.4.db", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if database, err := Open(path); err == nil {
		database.Close()
		t.Fatal("upgraded without a backup")
	}
	if r := role(t, path); r != "backupper" {
		t.Errorf("the database was changed: role %q", r)
	}
}

func TestFailedUpgradeChangesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locutus.db")
	oldDatabase(t, path, 4)
	saved := migrations
	defer func() { migrations = saved }()
	migrations = append(append([]string{}, saved...), `THIS IS NOT SQL`)
	if database, err := Open(path); err == nil {
		database.Close()
		t.Fatal("a broken migration was accepted")
	}
	if r := role(t, path); r != "backupper" {
		t.Errorf("half an upgrade: role %q", r)
	}
	migrations = saved
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	database.Close()
}

func TestNewDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "locutus.db")
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if list, _ := filepath.Glob(filepath.Join(dir, "*backup*")); len(list) != 0 {
		t.Errorf("backup of a new database: %v", list)
	}
	// A newer version has changed the database.
	if _, err := database.Exec(`INSERT INTO schema_version (version) VALUES (?)`, len(migrations)+1); err != nil {
		t.Fatal(err)
	}
	database.Close()
	if database, err = Open(path); err == nil {
		database.Close()
		t.Fatal("a database of a newer version was opened")
	} else if !strings.Contains(err.Error(), "newer version") {
		t.Error(err)
	}
}
