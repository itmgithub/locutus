package db

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// versionKey is the setting with the version of Locutus that last used the
// database (since v1.5).
const versionKey = "locutus_version"

// versionName is what a version looks like; it becomes part of a file name.
var versionName = regexp.MustCompile(`^v[0-9]+(\.[0-9]+)*$`)

// usedBy returns the version of Locutus that last used the database, of which
// schema migrations have been applied.
func usedBy(database *sql.DB, schema int) (string, error) {
	var v string
	err := database.QueryRow(`SELECT value FROM settings WHERE key = ?`, versionKey).Scan(&v)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if !versionName.MatchString(v) {
		// Older versions do not record it, but had one migration per minor version.
		v = fmt.Sprintf("v1.%d", schema-1)
	}
	return v, nil
}

// backupPath returns the name of the copy of the database at path as the
// given version of Locutus left it, such as locutus-backup-v1.4.db.
func backupPath(path, version string) string {
	ext := filepath.Ext(path)
	return strings.TrimSuffix(path, ext) + "-backup-" + version + ext
}

// backup copies the database, including what is still in the write-ahead log,
// to dest. An earlier copy is only replaced once the new one is complete.
func backup(database *sql.DB, dest string) error {
	tmp := dest + ".tmp"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Created first, so that the copy is private from the start; SQLite
	// accepts an existing file as long as it is empty.
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	if _, err := database.Exec(`VACUUM INTO ?`, tmp); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dest)
}

// removeOldBackups deletes the copies of the database at path, except keep.
// Only names that backupPath makes are touched, never copies made by hand.
func removeOldBackups(path, keep string) {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		log.Printf("clean up database backups: %v", err)
		return
	}
	before, after, _ := strings.Cut(filepath.Base(backupPath(path, "\x00")), "\x00")
	for _, e := range entries {
		v, ok := strings.CutPrefix(e.Name(), before)
		if !ok {
			continue
		}
		if v, ok = strings.CutSuffix(v, after); !ok || !versionName.MatchString(v) || e.Name() == filepath.Base(keep) {
			continue
		}
		if err := os.Remove(filepath.Join(filepath.Dir(path), e.Name())); err != nil {
			log.Printf("clean up database backups: %v", err)
			continue
		}
		log.Printf("database backup %s deleted", e.Name())
	}
}
