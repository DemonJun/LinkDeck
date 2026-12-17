package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"linkdeck/internal/domain"
)

// CreateSource inserts a new subscription source.
func (s *Store) CreateSource(ctx context.Context, src *domain.Source) error {
	now := time.Now().UTC()
	src.CreatedAt = now
	src.UpdatedAt = now
	if src.Status == "" {
		src.Status = domain.SourceStatusPending
	}
	if src.Parser == "" {
		src.Parser = domain.ParserAuto
	}
	tagsJSON, _ := json.Marshal(nonNilSlice(src.Tags))

	res, err := s.db.ExecContext(ctx, `
		INSERT INTO sources (
			name, type, parser, masked_host, node_prefix, speed_test_enabled, url_encrypted, payload_encrypted,
			tags_json, interval_minutes, paused, status, last_error, active_node_count,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		src.Name, string(src.Type), string(src.Parser), src.MaskedHost, src.NodePrefix, boolToInt(src.SpeedTestEnabled),
		src.URLEncrypted, src.PayloadEncrypted, string(tagsJSON),
		src.IntervalMinutes, boolToInt(src.Paused), string(src.Status),
		src.LastError, src.ActiveNodeCount, formatTime(now), formatTime(now),
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	src.ID = id
	return nil
}

// GetSource retrieves a source by ID.
func (s *Store) GetSource(ctx context.Context, id int64) (*domain.Source, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, type, parser, masked_host, node_prefix, speed_test_enabled, dns_policy_json, url_encrypted, payload_encrypted,
			tags_json, interval_minutes, paused, status, last_error, active_node_count,
			upload_bytes, download_bytes, total_bytes, expire_at, raw_userinfo, userinfo_sampled_at,
			last_synced_at, last_attempted_at, created_at, updated_at
		FROM sources WHERE id = ?`, id)
	return scanSource(row)
}

// ListSources returns all sources ordered by ID.
func (s *Store) ListSources(ctx context.Context) ([]domain.Source, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, type, parser, masked_host, node_prefix, speed_test_enabled, dns_policy_json, url_encrypted, payload_encrypted,
			tags_json, interval_minutes, paused, status, last_error, active_node_count,
			upload_bytes, download_bytes, total_bytes, expire_at, raw_userinfo, userinfo_sampled_at,
			last_synced_at, last_attempted_at, created_at, updated_at
		FROM sources ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Source
	for rows.Next() {
		src, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *src)
	}
	if out == nil {
		out = []domain.Source{}
	}
	return out, rows.Err()
}

// UpdateSource updates mutable metadata of a source.
func (s *Store) UpdateSource(ctx context.Context, src *domain.Source) error {
	now := time.Now().UTC()
	src.UpdatedAt = now
	tagsJSON, _ := json.Marshal(nonNilSlice(src.Tags))

	_, err := s.db.ExecContext(ctx, `
		UPDATE sources SET
			name = ?, parser = ?, masked_host = ?, node_prefix = ?, speed_test_enabled = ?, url_encrypted = ?, payload_encrypted = ?,
			tags_json = ?, interval_minutes = ?, paused = ?, updated_at = ?
		WHERE id = ?`,
		src.Name, string(src.Parser), src.MaskedHost, src.NodePrefix, boolToInt(src.SpeedTestEnabled), src.URLEncrypted, src.PayloadEncrypted,
		string(tagsJSON), src.IntervalMinutes, boolToInt(src.Paused), formatTime(now), src.ID,
	)
	return err
}

// SetSourcePaused toggles paused state and bumps snapshot revision.
func (s *Store) SetSourcePaused(ctx context.Context, id int64, paused bool) error {
	now := time.Now().UTC()
	res, err := s.db.ExecContext(ctx, `UPDATE sources SET paused = ?, updated_at = ? WHERE id = ?`, boolToInt(paused), formatTime(now), id)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return sql.ErrNoRows
	}
	_, err = s.BumpSnapshotRev(ctx)
	return err
}

// DeleteSource deletes a source and cascades its source_nodes/snapshots, then bumps snapshot revision.
func (s *Store) DeleteSource(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sources WHERE id = ?`, id)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return sql.ErrNoRows
	}
	// Clean up orphaned nodes that no longer belong to any source
	_, _ = s.db.ExecContext(ctx, `DELETE FROM nodes WHERE id NOT IN (SELECT DISTINCT node_id FROM source_nodes)`)
	_, err = s.BumpSnapshotRev(ctx)
	return err
}

// UpdateSourceSyncSuccess records a successful sync attempt, quota metadata, and node count.
func (s *Store) UpdateSourceSyncSuccess(ctx context.Context, src *domain.Source) error {
	now := time.Now().UTC()
	src.UpdatedAt = now
	dnsJSON := "{}"
	if len(src.DNSPolicy) > 0 {
		if b, err := json.Marshal(src.DNSPolicy); err == nil {
			dnsJSON = string(b)
		}
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE sources SET
			status = ?, last_error = '', active_node_count = ?, dns_policy_json = ?,
			upload_bytes = ?, download_bytes = ?, total_bytes = ?,
			expire_at = ?, raw_userinfo = ?, userinfo_sampled_at = ?,
			last_synced_at = ?, last_attempted_at = ?, updated_at = ?
		WHERE id = ?`,
		string(src.Status), src.ActiveNodeCount, dnsJSON,
		nullInt64(src.UploadBytes), nullInt64(src.DownloadBytes), nullInt64(src.TotalBytes),
		formatTimePtr(src.ExpireAt), src.RawUserinfo, formatTimePtr(src.UserinfoSampledAt),
		formatTimePtr(src.LastSyncedAt), formatTimePtr(src.LastAttemptedAt), formatTime(now),
		src.ID,
	)
	return err
}

// UpdateSourceSyncError records a failed sync while preserving existing nodes, quota, and last_synced_at.
func (s *Store) UpdateSourceSyncError(ctx context.Context, id int64, errMsg string) error {
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx, `
		UPDATE sources SET
			status = ?, last_error = ?, last_attempted_at = ?, updated_at = ?
		WHERE id = ?`,
		string(domain.SourceStatusError), errMsg, formatTime(now), formatTime(now), id,
	)
	return err
}

// CreateSourceSnapshot stores an immutable snapshot record for auditing & diagnostics.
func (s *Store) CreateSourceSnapshot(ctx context.Context, snap *domain.SourceSnapshot) error {
	now := time.Now().UTC()
	snap.CreatedAt = now
	reasonsJSON, _ := json.Marshal(nonNilSlice(snap.SkipReasons))

	res, err := s.db.ExecContext(ctx, `
		INSERT INTO source_snapshots (
			source_id, content_sha, success, raw_count, parsed_count, skipped_count,
			active_count, added_count, removed_count, changed_count,
			error_message, raw_userinfo, skip_reasons_json, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		snap.SourceID, snap.ContentSHA, boolToInt(snap.Success),
		snap.RawCount, snap.ParsedCount, snap.SkippedCount, snap.ActiveCount,
		snap.AddedCount, snap.RemovedCount, snap.ChangedCount,
		snap.ErrorMessage, snap.RawUserinfo, string(reasonsJSON), formatTime(now),
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	snap.ID = id
	return nil
}

// ListSourceSnapshots returns recent snapshots for a source.
func (s *Store) ListSourceSnapshots(ctx context.Context, sourceID int64, limit int) ([]domain.SourceSnapshot, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, source_id, content_sha, success, raw_count, parsed_count, skipped_count,
			active_count, added_count, removed_count, changed_count,
			error_message, raw_userinfo, skip_reasons_json, created_at
		FROM source_snapshots WHERE source_id = ? ORDER BY created_at DESC LIMIT ?`, sourceID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.SourceSnapshot
	for rows.Next() {
		var sn domain.SourceSnapshot
		var successInt int
		var reasonsJSON, createdStr string
		if err := rows.Scan(
			&sn.ID, &sn.SourceID, &sn.ContentSHA, &successInt,
			&sn.RawCount, &sn.ParsedCount, &sn.SkippedCount, &sn.ActiveCount,
			&sn.AddedCount, &sn.RemovedCount, &sn.ChangedCount,
			&sn.ErrorMessage, &sn.RawUserinfo, &reasonsJSON, &createdStr,
		); err != nil {
			return nil, err
		}
		sn.Success = successInt != 0
		sn.CreatedAt = parseTime(createdStr)
		_ = json.Unmarshal([]byte(reasonsJSON), &sn.SkipReasons)
		out = append(out, sn)
	}
	if out == nil {
		out = []domain.SourceSnapshot{}
	}
	return out, rows.Err()
}

type scannable interface {
	Scan(dest ...any) error
}

func scanSource(r scannable) (*domain.Source, error) {
	var src domain.Source
	var typ, parser, status, tagsJSON, dnsPolicyJSON, createdStr, updatedStr string
	var pausedInt, speedTestInt int
	var up, down, total sql.NullInt64
	var expireAt, sampledAt, syncedAt, attemptedAt sql.NullString

	err := r.Scan(
		&src.ID, &src.Name, &typ, &parser, &src.MaskedHost, &src.NodePrefix, &speedTestInt, &dnsPolicyJSON, &src.URLEncrypted, &src.PayloadEncrypted,
		&tagsJSON, &src.IntervalMinutes, &pausedInt, &status, &src.LastError, &src.ActiveNodeCount,
		&up, &down, &total, &expireAt, &src.RawUserinfo, &sampledAt,
		&syncedAt, &attemptedAt, &createdStr, &updatedStr,
	)
	if err != nil {
		return nil, err
	}
	src.Type = domain.SourceType(typ)
	src.Parser = domain.ParserType(parser)
	src.Status = domain.SourceStatus(status)
	src.Paused = pausedInt != 0
	src.SpeedTestEnabled = speedTestInt != 0
	src.UploadBytes = int64Ptr(up)
	src.DownloadBytes = int64Ptr(down)
	src.TotalBytes = int64Ptr(total)
	src.ExpireAt = parseTimePtr(expireAt)
	src.UserinfoSampledAt = parseTimePtr(sampledAt)
	src.LastSyncedAt = parseTimePtr(syncedAt)
	src.LastAttemptedAt = parseTimePtr(attemptedAt)
	src.CreatedAt = parseTime(createdStr)
	src.UpdatedAt = parseTime(updatedStr)
	_ = json.Unmarshal([]byte(tagsJSON), &src.Tags)
	if src.Tags == nil {
		src.Tags = []string{}
	}
	_ = json.Unmarshal([]byte(dnsPolicyJSON), &src.DNSPolicy)

	now := time.Now().UTC()
	if src.ExpireAt != nil && src.ExpireAt.Before(now) {
		src.IsExpired = true
	}
	if src.TotalBytes != nil && *src.TotalBytes > 0 {
		var used int64
		if src.UploadBytes != nil {
			used += *src.UploadBytes
		}
		if src.DownloadBytes != nil {
			used += *src.DownloadBytes
		}
		if used > *src.TotalBytes {
			src.IsOverQuota = true
		}
	}
	return &src, nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func makeNodeID(fingerprint string) string {
	if len(fingerprint) >= 12 {
		return fmt.Sprintf("N-%s", fingerprint[:12])
	}
	return "N-" + fingerprint
}
