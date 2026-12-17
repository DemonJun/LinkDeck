package store

import (
	"context"
	"database/sql"
	"time"

	"linkdeck/internal/domain"
)

// CreateJob inserts a new async job.
func (s *Store) CreateJob(ctx context.Context, j *domain.Job) error {
	now := time.Now().UTC()
	j.CreatedAt = now
	j.UpdatedAt = now
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO jobs (id, type, target_ref, idempotency_key, status, progress, total, summary, error, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		j.ID, j.Type, j.TargetRef, j.IdempKey, string(j.Status),
		j.Progress, j.Total, j.Summary, j.Error, formatTime(now), formatTime(now),
	)
	return err
}

// FindActiveJobByIdempKey checks if a pending/running job with the same idempotency key already exists.
func (s *Store) FindActiveJobByIdempKey(ctx context.Context, key string) (*domain.Job, error) {
	if key == "" {
		return nil, nil
	}
	row := s.db.QueryRowContext(ctx, `
		SELECT id, type, target_ref, idempotency_key, status, progress, total, summary, error, created_at, updated_at, completed_at
		FROM jobs WHERE idempotency_key = ? AND status IN ('pending', 'running') ORDER BY created_at DESC LIMIT 1`, key)
	j, err := scanJob(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return j, err
}

// GetJob retrieves a job by ID.
func (s *Store) GetJob(ctx context.Context, id string) (*domain.Job, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, type, target_ref, idempotency_key, status, progress, total, summary, error, created_at, updated_at, completed_at
		FROM jobs WHERE id = ?`, id)
	return scanJob(row)
}

// ListJobs returns recent jobs.
func (s *Store) ListJobs(ctx context.Context, limit int) ([]domain.Job, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, type, target_ref, idempotency_key, status, progress, total, summary, error, created_at, updated_at, completed_at
		FROM jobs ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	if out == nil {
		out = []domain.Job{}
	}
	return out, rows.Err()
}

// CountRunningJobs returns the number of currently pending or running jobs.
func (s *Store) CountRunningJobs(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM jobs WHERE status IN ('pending', 'running')`).Scan(&n)
	return n, err
}

// UpdateJob updates job status, progress, summary, and error.
func (s *Store) UpdateJob(ctx context.Context, id string, status domain.JobStatus, progress, total int, summary, errMsg string) error {
	now := time.Now().UTC()
	var completed sql.NullString
	if status == domain.JobSuccess || status == domain.JobFailed {
		completed = sql.NullString{String: formatTime(now), Valid: true}
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE jobs SET status = ?, progress = ?, total = ?, summary = ?, error = ?, updated_at = ?, completed_at = COALESCE(?, completed_at)
		WHERE id = ?`,
		string(status), progress, total, summary, errMsg, formatTime(now), completed, id,
	)
	return err
}

// RecoverInterruptedJobs marks any jobs left pending/running from a prior crash/restart as failed with an explainable note.
func (s *Store) RecoverInterruptedJobs(ctx context.Context) error {
	now := formatTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
		UPDATE jobs SET status = 'failed', error = '服务重启中断，请重新触发任务', updated_at = ?, completed_at = ?
		WHERE status IN ('pending', 'running')`, now, now)
	return err
}

// AddEvent appends an operational audit event.
func (s *Store) AddEvent(ctx context.Context, kind, title, detail string) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO audit_events (kind, title, detail, created_at) VALUES (?, ?, ?, ?)`,
		kind, title, detail, formatTime(time.Now().UTC()),
	)
	return err
}

// ListEvents returns the most recent audit events.
func (s *Store) ListEvents(ctx context.Context, limit int) ([]domain.AuditEvent, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, kind, title, detail, created_at FROM audit_events ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.AuditEvent
	for rows.Next() {
		var e domain.AuditEvent
		var createdStr string
		if err := rows.Scan(&e.ID, &e.Kind, &e.Title, &e.Detail, &createdStr); err != nil {
			return nil, err
		}
		e.CreatedAt = parseTime(createdStr)
		out = append(out, e)
	}
	if out == nil {
		out = []domain.AuditEvent{}
	}
	return out, rows.Err()
}

func scanJob(r scannable) (*domain.Job, error) {
	var j domain.Job
	var status, createdStr, updatedStr string
	var completed sql.NullString
	err := r.Scan(
		&j.ID, &j.Type, &j.TargetRef, &j.IdempKey, &status,
		&j.Progress, &j.Total, &j.Summary, &j.Error,
		&createdStr, &updatedStr, &completed,
	)
	if err != nil {
		return nil, err
	}
	j.Status = domain.JobStatus(status)
	j.CreatedAt = parseTime(createdStr)
	j.UpdatedAt = parseTime(updatedStr)
	j.CompletedAt = parseTimePtr(completed)
	return &j, nil
}
