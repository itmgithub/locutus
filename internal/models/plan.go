package models

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Default retention: what a new backup plan keeps when pruning.
const (
	DefaultKeepHourly  = 24
	DefaultKeepDaily   = 7
	DefaultKeepWeekly  = 4
	DefaultKeepMonthly = 6
)

// BackupPlan is the configuration of the scheduled jobs of a client system:
// backup, prune, diff and restore, and the summary mail.
// Schedules are 5-field cron expressions (minute hour day month weekday).
type BackupPlan struct {
	SystemID      int64
	Enabled       bool
	Paths         []string
	Excludes      []string
	Compression   string
	OneFileSystem bool
	Schedule      string
	PruneEnabled  bool
	PruneSchedule string
	KeepHourly    int
	KeepDaily     int
	KeepWeekly    int
	KeepMonthly   int
	KeepYearly    int
	// Where the output of scheduled backups and prunes is mailed; "" is
	// nowhere. A comma separated list of addresses.
	BackupEmail string
	// BackupEmailFailed: BackupEmail only gets the backups that failed.
	BackupEmailFailed bool
	PruneEmail        string
	NextBackupAt      time.Time
	NextPruneAt       time.Time

	// The scheduled diff compares the last two backups.
	DiffEnabled  bool
	DiffSchedule string
	DiffEmail    string
	NextDiffAt   time.Time

	// The scheduled restore puts RestorePaths of the last backup in a fixed
	// place. RestoreTargetID 0 is the Locutus container itself; the name is
	// kept to recognise a target that has been deleted.
	RestoreEnabled     bool
	RestoreSchedule    string
	RestorePaths       []string // archive paths, without the leading slash
	RestoreTargetID    int64
	RestoreTargetName  string
	RestoreDestination string
	RestoreOverwrite   bool
	RestoreEmail       string
	NextRestoreAt      time.Time

	// The summary mail covers the backups that finished after SummarySince, the
	// end of the previous summary. Before the first one it is zero: that
	// summary only has the last backup.
	// SummaryError is why the last one could not be mailed.
	SummaryEnabled  bool
	SummarySchedule string
	SummaryEmail    string
	NextSummaryAt   time.Time
	SummarySince    time.Time
	SummaryError    string

	UpdatedBy string
	UpdatedAt time.Time
}

// DefaultPlan returns the plan used for a client without configuration.
func DefaultPlan(systemID int64) *BackupPlan {
	return &BackupPlan{
		SystemID:      systemID,
		Compression:   "lz4",
		Schedule:      "0 * * * *",
		PruneSchedule: "30 3 * * *",
		KeepHourly:    DefaultKeepHourly,
		KeepDaily:     DefaultKeepDaily,
		KeepWeekly:    DefaultKeepWeekly,
		KeepMonthly:   DefaultKeepMonthly,
		DiffSchedule:  "0 7 * * *",
		// Without overwriting, only the first scheduled restore would do something.
		RestoreSchedule:  "0 6 * * *",
		RestoreOverwrite: true,
		SummarySchedule:  "0 8 * * 1",
	}
}

func splitLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

const planColumns = `system_id, enabled, paths, excludes, compression, one_file_system, schedule, prune_enabled,
	prune_schedule, keep_hourly, keep_daily, keep_weekly, keep_monthly, keep_yearly, next_backup_at, next_prune_at,
	updated_by, updated_at, backup_email, prune_email,
	diff_enabled, diff_schedule, diff_email, next_diff_at, restore_enabled, restore_schedule, restore_paths,
	restore_target_id, restore_target_name, restore_destination, restore_overwrite, restore_email, next_restore_at,
	summary_enabled, summary_schedule, summary_email, next_summary_at, summary_since, summary_error, backup_email_failed`

// planColumnCount is the number of columns in planColumns.
const planColumnCount = 40

func scanPlan(row interface{ Scan(...any) error }) (*BackupPlan, error) {
	var p BackupPlan
	var paths, excludes, restorePaths string
	var nextBackup, nextPrune, nextDiff, nextRestore, nextSummary, since, updated int64
	if err := row.Scan(&p.SystemID, &p.Enabled, &paths, &excludes, &p.Compression, &p.OneFileSystem, &p.Schedule,
		&p.PruneEnabled, &p.PruneSchedule, &p.KeepHourly, &p.KeepDaily, &p.KeepWeekly, &p.KeepMonthly, &p.KeepYearly,
		&nextBackup, &nextPrune, &p.UpdatedBy, &updated, &p.BackupEmail, &p.PruneEmail,
		&p.DiffEnabled, &p.DiffSchedule, &p.DiffEmail, &nextDiff, &p.RestoreEnabled, &p.RestoreSchedule, &restorePaths,
		&p.RestoreTargetID, &p.RestoreTargetName, &p.RestoreDestination, &p.RestoreOverwrite, &p.RestoreEmail, &nextRestore,
		&p.SummaryEnabled, &p.SummarySchedule, &p.SummaryEmail, &nextSummary, &since, &p.SummaryError,
		&p.BackupEmailFailed); err != nil {
		return nil, err
	}
	p.Paths, p.Excludes, p.RestorePaths = splitLines(paths), splitLines(excludes), splitLines(restorePaths)
	p.NextSummaryAt, p.SummarySince = unixTime(nextSummary), unixTime(since)
	p.NextDiffAt, p.NextRestoreAt = unixTime(nextDiff), unixTime(nextRestore)
	p.NextBackupAt, p.NextPruneAt, p.UpdatedAt = unixTime(nextBackup), unixTime(nextPrune), unixTime(updated)
	return &p, nil
}

// GetPlan returns the plan of a client, or the default plan if none is stored.
func (st *Store) GetPlan(systemID int64) (*BackupPlan, error) {
	p, err := scanPlan(st.db.QueryRow(`SELECT `+planColumns+` FROM backup_plans WHERE system_id = ?`, systemID))
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultPlan(systemID), nil
	}
	return p, err
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// SavePlan stores a plan, including the next run times.
func (st *Store) SavePlan(p *BackupPlan) error {
	_, err := st.db.Exec(`INSERT INTO backup_plans (`+planColumns+`) VALUES (`+placeholders(planColumnCount)+`)
		ON CONFLICT (system_id) DO UPDATE SET enabled = excluded.enabled, paths = excluded.paths,
		excludes = excluded.excludes, compression = excluded.compression, one_file_system = excluded.one_file_system,
		schedule = excluded.schedule, prune_enabled = excluded.prune_enabled, prune_schedule = excluded.prune_schedule,
		keep_hourly = excluded.keep_hourly, keep_daily = excluded.keep_daily, keep_weekly = excluded.keep_weekly,
		keep_monthly = excluded.keep_monthly, keep_yearly = excluded.keep_yearly, next_backup_at = excluded.next_backup_at,
		next_prune_at = excluded.next_prune_at, updated_by = excluded.updated_by, updated_at = excluded.updated_at,
		backup_email = excluded.backup_email, prune_email = excluded.prune_email,
		diff_enabled = excluded.diff_enabled, diff_schedule = excluded.diff_schedule, diff_email = excluded.diff_email,
		next_diff_at = excluded.next_diff_at, restore_enabled = excluded.restore_enabled,
		restore_schedule = excluded.restore_schedule, restore_paths = excluded.restore_paths,
		restore_target_id = excluded.restore_target_id, restore_target_name = excluded.restore_target_name,
		restore_destination = excluded.restore_destination, restore_overwrite = excluded.restore_overwrite,
		restore_email = excluded.restore_email, next_restore_at = excluded.next_restore_at,
		summary_enabled = excluded.summary_enabled, summary_schedule = excluded.summary_schedule,
		summary_email = excluded.summary_email, next_summary_at = excluded.next_summary_at,
		summary_since = excluded.summary_since, summary_error = excluded.summary_error,
		backup_email_failed = excluded.backup_email_failed`,
		p.SystemID, p.Enabled, strings.Join(p.Paths, "\n"), strings.Join(p.Excludes, "\n"), p.Compression,
		p.OneFileSystem, p.Schedule, p.PruneEnabled, p.PruneSchedule, p.KeepHourly, p.KeepDaily, p.KeepWeekly,
		p.KeepMonthly, p.KeepYearly, unixOrZero(p.NextBackupAt), unixOrZero(p.NextPruneAt), p.UpdatedBy, now(),
		p.BackupEmail, p.PruneEmail, p.DiffEnabled, p.DiffSchedule, p.DiffEmail, unixOrZero(p.NextDiffAt),
		p.RestoreEnabled, p.RestoreSchedule, strings.Join(p.RestorePaths, "\n"), p.RestoreTargetID, p.RestoreTargetName,
		p.RestoreDestination, p.RestoreOverwrite, p.RestoreEmail, unixOrZero(p.NextRestoreAt),
		p.SummaryEnabled, p.SummarySchedule, p.SummaryEmail, unixOrZero(p.NextSummaryAt), unixOrZero(p.SummarySince), p.SummaryError,
		p.BackupEmailFailed)
	return err
}

// ListActivePlans returns all plans with at least one enabled schedule.
func (st *Store) ListActivePlans() ([]*BackupPlan, error) {
	rows, err := st.db.Query(`SELECT ` + planColumns + ` FROM backup_plans
		WHERE enabled = 1 OR prune_enabled = 1 OR diff_enabled = 1 OR restore_enabled = 1
		OR summary_enabled = 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []*BackupPlan
	for rows.Next() {
		p, err := scanPlan(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

// SetNextBackup records when the next scheduled backup runs.
func (st *Store) SetNextBackup(systemID int64, t time.Time) error {
	_, err := st.db.Exec(`UPDATE backup_plans SET next_backup_at = ? WHERE system_id = ?`, unixOrZero(t), systemID)
	return err
}

// SetNextPrune records when the next scheduled prune runs.
func (st *Store) SetNextPrune(systemID int64, t time.Time) error {
	_, err := st.db.Exec(`UPDATE backup_plans SET next_prune_at = ? WHERE system_id = ?`, unixOrZero(t), systemID)
	return err
}

// SetNextDiff records when the next scheduled diff runs.
func (st *Store) SetNextDiff(systemID int64, t time.Time) error {
	_, err := st.db.Exec(`UPDATE backup_plans SET next_diff_at = ? WHERE system_id = ?`, unixOrZero(t), systemID)
	return err
}

// SetNextRestore records when the next scheduled restore runs.
func (st *Store) SetNextRestore(systemID int64, t time.Time) error {
	_, err := st.db.Exec(`UPDATE backup_plans SET next_restore_at = ? WHERE system_id = ?`, unixOrZero(t), systemID)
	return err
}

// SetNextSummary records when the next summary is mailed.
func (st *Store) SetNextSummary(systemID int64, t time.Time) error {
	_, err := st.db.Exec(`UPDATE backup_plans SET next_summary_at = ? WHERE system_id = ?`, unixOrZero(t), systemID)
	return err
}

// SummarySent records that the backups up to and including until have been
// mailed, and when the next summary is due.
func (st *Store) SummarySent(systemID int64, until, next time.Time) error {
	_, err := st.db.Exec(`UPDATE backup_plans SET summary_since = ?, next_summary_at = ?, summary_error = '' WHERE system_id = ?`,
		unixOrZero(until), unixOrZero(next), systemID)
	return err
}

// SetSummaryError records why a summary could not be mailed.
func (st *Store) SetSummaryError(systemID int64, msg string) error {
	_, err := st.db.Exec(`UPDATE backup_plans SET summary_error = ? WHERE system_id = ?`, msg, systemID)
	return err
}
