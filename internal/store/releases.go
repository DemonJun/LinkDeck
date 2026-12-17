package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"linkdeck/internal/domain"
)

// CreateReleaseAtomically persists a release and all its client/scope artifacts in a single SQLite transaction,
// marking the new release as active and deactivating prior ones.
func (s *Store) CreateReleaseAtomically(ctx context.Context, rel *domain.Release, artifacts []domain.ReleaseArtifact) error {
	now := time.Now().UTC()
	rel.PublishedAt = now

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var maxSeq int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM releases`).Scan(&maxSeq); err != nil {
		return err
	}
	rel.Seq = maxSeq + 1
	rel.Version = fmt.Sprintf("R-%03d", rel.Seq)
	rel.IsActive = true

	membersJSON, err := json.Marshal(rel.Members)
	if err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `UPDATE releases SET is_active = 0 WHERE is_active = 1`); err != nil {
		return err
	}

	res, err := tx.ExecContext(ctx, `
		INSERT INTO releases (
			seq, version, snapshot_rev, candidate_hash, runner_id, address_family,
			rule_version, note, members_json, is_active, published_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)`,
		rel.Seq, rel.Version, rel.SnapshotRev, rel.CandidateHash,
		rel.RunnerID, rel.AddressFamily, rel.RuleVersion, rel.Note,
		string(membersJSON), formatTime(now),
	)
	if err != nil {
		return err
	}
	relID, err := res.LastInsertId()
	if err != nil {
		return err
	}
	rel.ID = relID

	for _, a := range artifacts {
		nodeIDsJSON, _ := json.Marshal(nonNilSlice(a.NodeIDs))
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO release_artifacts (
				release_id, format, scope, content_type, payload_encrypted,
				masked_body, etag, node_count, node_ids_json
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			relID, string(a.Format), string(a.Scope), a.ContentType,
			a.PayloadEnc, a.MaskedBody, a.ETag, a.NodeCount, string(nodeIDsJSON),
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetActiveRelease returns the currently active release, or nil if none published yet.
func (s *Store) GetActiveRelease(ctx context.Context) (*domain.Release, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, seq, version, snapshot_rev, candidate_hash, runner_id, address_family,
			rule_version, note, members_json, is_active, published_at
		FROM releases WHERE is_active = 1 LIMIT 1`)
	rel, err := scanRelease(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return rel, err
}

// GetReleaseByVersion fetches a release by version string (e.g. R-001).
func (s *Store) GetReleaseByVersion(ctx context.Context, version string) (*domain.Release, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, seq, version, snapshot_rev, candidate_hash, runner_id, address_family,
			rule_version, note, members_json, is_active, published_at
		FROM releases WHERE version = ?`, version)
	return scanRelease(row)
}

// ListReleases returns all releases newest first.
func (s *Store) ListReleases(ctx context.Context, limit int) ([]domain.Release, error) {
	if limit <= 0 {
		limit = 30
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, seq, version, snapshot_rev, candidate_hash, runner_id, address_family,
			rule_version, note, members_json, is_active, published_at
		FROM releases ORDER BY seq DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.Release
	for rows.Next() {
		r, err := scanRelease(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	if out == nil {
		out = []domain.Release{}
	}
	return out, rows.Err()
}

// ActivateRelease switches the active release pointer (used for verified rollback).
func (s *Store) ActivateRelease(ctx context.Context, releaseID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE releases SET is_active = 0 WHERE is_active = 1`); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `UPDATE releases SET is_active = 1 WHERE id = ?`, releaseID)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

// GetReleaseArtifact loads a specific artifact for (releaseID, format, scope).
func (s *Store) GetReleaseArtifact(ctx context.Context, releaseID int64, format domain.ClientFormat, scope domain.FeedScope) (*domain.ReleaseArtifact, error) {
	var a domain.ReleaseArtifact
	var fmtStr, scopeStr, nodeIDsJSON string
	err := s.db.QueryRowContext(ctx, `
		SELECT id, release_id, format, scope, content_type, payload_encrypted,
			masked_body, etag, node_count, node_ids_json
		FROM release_artifacts WHERE release_id = ? AND format = ? AND scope = ?`,
		releaseID, string(format), string(scope),
	).Scan(
		&a.ID, &a.ReleaseID, &fmtStr, &scopeStr, &a.ContentType,
		&a.PayloadEnc, &a.MaskedBody, &a.ETag, &a.NodeCount, &nodeIDsJSON,
	)
	if err != nil {
		return nil, err
	}
	a.Format = domain.ClientFormat(fmtStr)
	a.Scope = domain.FeedScope(scopeStr)
	_ = json.Unmarshal([]byte(nodeIDsJSON), &a.NodeIDs)
	return &a, nil
}

// ListReleaseArtifacts loads all artifacts for a release.
func (s *Store) ListReleaseArtifacts(ctx context.Context, releaseID int64) ([]domain.ReleaseArtifact, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, release_id, format, scope, content_type, payload_encrypted,
			masked_body, etag, node_count, node_ids_json
		FROM release_artifacts WHERE release_id = ?`, releaseID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.ReleaseArtifact
	for rows.Next() {
		var a domain.ReleaseArtifact
		var fmtStr, scopeStr, nodeIDsJSON string
		if err := rows.Scan(
			&a.ID, &a.ReleaseID, &fmtStr, &scopeStr, &a.ContentType,
			&a.PayloadEnc, &a.MaskedBody, &a.ETag, &a.NodeCount, &nodeIDsJSON,
		); err != nil {
			return nil, err
		}
		a.Format = domain.ClientFormat(fmtStr)
		a.Scope = domain.FeedScope(scopeStr)
		_ = json.Unmarshal([]byte(nodeIDsJSON), &a.NodeIDs)
		out = append(out, a)
	}
	return out, rows.Err()
}

// CreateFeedToken stores a hashed per-device pull token.
func (s *Store) CreateFeedToken(ctx context.Context, tok *domain.FeedToken) error {
	now := time.Now().UTC()
	tok.CreatedAt = now
	fmtsJSON, _ := json.Marshal(tok.AllowedFormats)
	scopesJSON, _ := json.Marshal(tok.AllowedScopes)

	res, err := s.db.ExecContext(ctx, `
		INSERT INTO feed_tokens (
			name, prefix, token_hash, allowed_formats_json, allowed_scopes_json,
			revoked, expires_at, created_at
		) VALUES (?, ?, ?, ?, ?, 0, ?, ?)`,
		tok.Name, tok.Prefix, tok.TokenHash, string(fmtsJSON), string(scopesJSON),
		formatTimePtr(tok.ExpiresAt), formatTime(now),
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	tok.ID = id
	return nil
}

// ListFeedTokens lists all feed tokens (never returning secrets).
func (s *Store) ListFeedTokens(ctx context.Context) ([]domain.FeedToken, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, prefix, token_hash, allowed_formats_json, allowed_scopes_json,
			revoked, revoked_at, expires_at, last_used_at, created_at
		FROM feed_tokens ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.FeedToken
	for rows.Next() {
		t, err := scanFeedToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	if out == nil {
		out = []domain.FeedToken{}
	}
	return out, rows.Err()
}

// FindFeedTokenByHash looks up a token by its SHA-256 hash.
func (s *Store) FindFeedTokenByHash(ctx context.Context, hash string) (*domain.FeedToken, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, prefix, token_hash, allowed_formats_json, allowed_scopes_json,
			revoked, revoked_at, expires_at, last_used_at, created_at
		FROM feed_tokens WHERE token_hash = ?`, hash)
	return scanFeedToken(row)
}

// TouchFeedToken updates last_used_at.
func (s *Store) TouchFeedToken(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE feed_tokens SET last_used_at = ? WHERE id = ?`, formatTime(time.Now().UTC()), id)
	return err
}

// RevokeFeedToken marks a token as revoked immediately.
func (s *Store) RevokeFeedToken(ctx context.Context, id int64) error {
	now := formatTime(time.Now().UTC())
	res, err := s.db.ExecContext(ctx, `UPDATE feed_tokens SET revoked = 1, revoked_at = ? WHERE id = ?`, now, id)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func scanRelease(r scannable) (*domain.Release, error) {
	var rel domain.Release
	var membersJSON, pubStr string
	var activeInt int
	err := r.Scan(
		&rel.ID, &rel.Seq, &rel.Version, &rel.SnapshotRev, &rel.CandidateHash,
		&rel.RunnerID, &rel.AddressFamily, &rel.RuleVersion, &rel.Note,
		&membersJSON, &activeInt, &pubStr,
	)
	if err != nil {
		return nil, err
	}
	rel.IsActive = activeInt != 0
	rel.PublishedAt = parseTime(pubStr)
	_ = json.Unmarshal([]byte(membersJSON), &rel.Members)
	return &rel, nil
}

func scanFeedToken(r scannable) (*domain.FeedToken, error) {
	var tok domain.FeedToken
	var fmtsJSON, scopesJSON, createdStr string
	var revokedInt int
	var revokedAt, expiresAt, lastUsedAt sql.NullString
	err := r.Scan(
		&tok.ID, &tok.Name, &tok.Prefix, &tok.TokenHash, &fmtsJSON, &scopesJSON,
		&revokedInt, &revokedAt, &expiresAt, &lastUsedAt, &createdStr,
	)
	if err != nil {
		return nil, err
	}
	tok.Revoked = revokedInt != 0
	tok.RevokedAt = parseTimePtr(revokedAt)
	tok.ExpiresAt = parseTimePtr(expiresAt)
	tok.LastUsedAt = parseTimePtr(lastUsedAt)
	tok.CreatedAt = parseTime(createdStr)
	_ = json.Unmarshal([]byte(fmtsJSON), &tok.AllowedFormats)
	_ = json.Unmarshal([]byte(scopesJSON), &tok.AllowedScopes)
	return &tok, nil
}
