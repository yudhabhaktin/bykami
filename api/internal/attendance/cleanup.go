package attendance

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// CleanupResult is one purge run's summary.
type CleanupResult struct {
	ID          string `json:"id"`
	TriggerType string `json:"trigger_type"`
	DryRun      bool   `json:"dry_run"`
	Scanned     int    `json:"scanned_count"`
	Deleted     int    `json:"deleted_count"`
	Failed      int    `json:"failed_count"`
	DurationMS  int64  `json:"duration_ms"`
	ErrorSample string `json:"error_sample,omitempty"`
}

type expiryRow struct {
	id      string
	key     string
	storage string
}

// Cleanup deletes photo objects whose retention has passed and marks the rows
// DELETED. Attendance columns are untouched. A dry run counts what would be
// deleted and changes nothing.
func (s *Service) Cleanup(ctx context.Context, trigger string, dryRun bool) (CleanupResult, error) {
	if trigger != "CRON" {
		trigger = "MANUAL"
	}
	start := s.now()
	nowUnix := start.Unix()

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, COALESCE(photo_storage_key, ''), COALESCE(photo_storage, '')
		  FROM attendance_logs
		 WHERE photo_status = 'AVAILABLE' AND photo_expires_at <= ?
		 ORDER BY photo_expires_at ASC, id ASC`, nowUnix)
	if err != nil {
		return CleanupResult{}, err
	}
	var due []expiryRow
	for rows.Next() {
		var r expiryRow
		if err := rows.Scan(&r.id, &r.key, &r.storage); err != nil {
			rows.Close()
			return CleanupResult{}, err
		}
		due = append(due, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return CleanupResult{}, err
	}
	rows.Close()

	res := CleanupResult{
		ID:          newID(),
		TriggerType: trigger,
		DryRun:      dryRun,
		Scanned:     len(due),
	}

	if !dryRun {
		var errSamples []string
		for _, r := range due {
			// A photo written while a different backend was configured must
			// not be deleted (or stamped DELETED) against this backend: the
			// delete would be a no-op and the old object would be orphaned.
			if r.storage != "" && r.storage != s.storageDriver {
				res.Failed++
				if len(errSamples) < 3 {
					errSamples = append(errSamples, fmt.Sprintf("row %s is on %q storage, configured %q", r.id, r.storage, s.storageDriver))
				}
				continue
			}
			if r.key != "" {
				if err := s.store.Delete(ctx, r.key); err != nil && !errors.Is(err, ErrNotFound) {
					res.Failed++
					if len(errSamples) < 3 {
						errSamples = append(errSamples, err.Error())
					}
					continue
				}
			}
			updated, err := s.db.ExecContext(ctx, `
				UPDATE attendance_logs
				   SET photo_status = 'DELETED', photo_deleted_at = ?, photo_storage_key = NULL
				 WHERE id = ? AND photo_status = 'AVAILABLE'`,
				nowUnix, r.id)
			if err != nil {
				res.Failed++
				if len(errSamples) < 3 {
					errSamples = append(errSamples, err.Error())
				}
				continue
			}
			if n, _ := updated.RowsAffected(); n > 0 {
				res.Deleted++
			}
		}
		res.ErrorSample = strings.Join(errSamples, " | ")
	}

	finish := s.now()
	res.DurationMS = finish.Sub(start).Milliseconds()
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO attendance_cleanup_runs
			(id, started_at, finished_at, trigger_type, dry_run, scanned_count, deleted_count, failed_count, duration_ms, error_sample)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''))`,
		res.ID, start.Unix(), finish.Unix(), trigger, boolInt(dryRun), res.Scanned, res.Deleted, res.Failed, res.DurationMS,
		res.ErrorSample); err != nil {
		return CleanupResult{}, fmt.Errorf("attendance: record cleanup run: %w", err)
	}
	return res, nil
}

// CleanupRun is one recorded purge run for the admin's system page.
type CleanupRun struct {
	ID          string `json:"id"`
	StartedAt   string `json:"started_at"`
	FinishedAt  string `json:"finished_at,omitempty"`
	TriggerType string `json:"trigger_type"`
	DryRun      bool   `json:"dry_run"`
	Scanned     int    `json:"scanned_count"`
	Deleted     int    `json:"deleted_count"`
	Failed      int    `json:"failed_count"`
	DurationMS  int64  `json:"duration_ms"`
	ErrorSample string `json:"error_sample,omitempty"`
}

// CleanupRuns returns recent runs, newest first.
func (s *Service) CleanupRuns(ctx context.Context, limit int) ([]CleanupRun, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, started_at, finished_at, trigger_type, dry_run, scanned_count, deleted_count, failed_count,
		       duration_ms, COALESCE(error_sample, '')
		  FROM attendance_cleanup_runs ORDER BY started_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CleanupRun{}
	for rows.Next() {
		var (
			r        CleanupRun
			started  int64
			finished sql.NullInt64
			dry      int
		)
		if err := rows.Scan(&r.ID, &started, &finished, &r.TriggerType, &dry, &r.Scanned, &r.Deleted,
			&r.Failed, &r.DurationMS, &r.ErrorSample); err != nil {
			return nil, err
		}
		r.StartedAt = FormatUTC(time.Unix(started, 0).UTC())
		if finished.Valid {
			r.FinishedAt = FormatUTC(time.Unix(finished.Int64, 0).UTC())
		}
		r.DryRun = dry != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

// nextDailyUTC returns the next instant at HH:MM UTC strictly after now.
func nextDailyUTC(now time.Time, hhmm string) (time.Time, error) {
	parts := strings.Split(strings.TrimSpace(hhmm), ":")
	if len(parts) != 2 {
		return time.Time{}, fmt.Errorf("attendance: cleanup time want HH:MM, got %q", hhmm)
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return time.Time{}, fmt.Errorf("attendance: cleanup time out of range %q", hhmm)
	}
	utc := now.UTC()
	next := time.Date(utc.Year(), utc.Month(), utc.Day(), h, m, 0, 0, time.UTC)
	if !next.After(utc) {
		next = next.Add(24 * time.Hour)
	}
	return next, nil
}

// Run starts the background loops: the outbox retry ticker (every 30 seconds)
// and the daily photo purge (default 19:15 UTC = 02:15 WIB). It returns when
// ctx is cancelled. Wrong configuration is logged, not fatal for the server.
func (s *Service) Run(ctx context.Context) {
	// One sweep at startup, so a box restarted after its scheduled time does
	// not wait a whole day to retry notifications.
	if _, err := s.DispatchPending(ctx); err != nil && !errors.Is(err, context.Canceled) {
		s.log.Error("attendance: outbox startup sweep", "err", err)
	}

	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if _, err := s.DispatchPending(ctx); err != nil && !errors.Is(err, context.Canceled) {
					s.log.Error("attendance: outbox sweep", "err", err)
				}
			}
		}
	}()

	go func() {
		cleanupAt := s.cleanupAtUTC
		if cleanupAt == "" {
			cleanupAt = "19:15"
		}
		for {
			next, err := nextDailyUTC(s.now(), cleanupAt)
			if err != nil {
				s.log.Error("attendance: bad cleanup schedule; disabled", "value", cleanupAt, "err", err)
				return
			}
			timer := time.NewTimer(time.Until(next))
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				if res, err := s.Cleanup(ctx, "CRON", false); err != nil {
					if !errors.Is(err, context.Canceled) {
						s.log.Error("attendance: scheduled cleanup failed", "err", err)
					}
				} else {
					s.log.Info("attendance: scheduled cleanup",
						"scanned", res.Scanned, "deleted", res.Deleted, "failed", res.Failed, "duration_ms", res.DurationMS)
				}
			}
		}
	}()
}
