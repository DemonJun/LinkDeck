package store

import (
	"context"
	"database/sql"
	"time"

	"linkdeck/internal/domain"
)

type probeKey struct {
	nodeID string
	target domain.ProbeTarget
}

// SaveProbeResult inserts a new probe result row.
func (s *Store) SaveProbeResult(ctx context.Context, r *domain.ProbeResult) error {
	var latency sql.NullInt64
	if r.LatencyMS != nil {
		latency = sql.NullInt64{Int64: int64(*r.LatencyMS), Valid: true}
	}
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO probe_results (
			run_id, node_id, node_revision, target, runner_id, address_family, rule_version,
			status, latency_ms, http_status, exit_evidence, reason_code, reason_detail,
			checked_at, expires_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.RunID, r.NodeID, r.NodeRevision, string(r.Target),
		r.RunnerID, r.AddressFamily, r.RuleVersion, string(r.Status),
		latency, r.HTTPStatus, r.ExitEvidence, r.ReasonCode, r.ReasonDetail,
		formatTime(r.CheckedAt), formatTime(r.ExpiresAt),
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err == nil {
		r.ID = id
	}
	return nil
}

// LatestProbeResultsMap loads the most recent probe result per (node_id, target) for a given runner and address family.
func (s *Store) LatestProbeResultsMap(ctx context.Context, runnerID, addressFamily string) (map[probeKey]*domain.ProbeResult, error) {
	query := `
		SELECT p.id, p.run_id, p.node_id, p.node_revision, p.target, p.runner_id,
			p.address_family, p.rule_version, p.status, p.latency_ms, p.http_status,
			p.exit_evidence, p.reason_code, p.reason_detail, p.checked_at, p.expires_at
		FROM probe_results p
		INNER JOIN (
			SELECT node_id, target, MAX(id) AS max_id
			FROM probe_results
			WHERE (? = '' OR runner_id = ?) AND (? = '' OR address_family = ?)
			GROUP BY node_id, target
		) latest ON p.id = latest.max_id`

	rows, err := s.db.QueryContext(ctx, query, runnerID, runnerID, addressFamily, addressFamily)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[probeKey]*domain.ProbeResult)
	for rows.Next() {
		r, err := scanProbeResult(rows)
		if err != nil {
			return nil, err
		}
		out[probeKey{nodeID: r.NodeID, target: r.Target}] = r
	}
	return out, rows.Err()
}

// ListNodeProbeHistory returns recent probe results for a node.
func (s *Store) ListNodeProbeHistory(ctx context.Context, nodeID string, limit int) ([]domain.ProbeResult, error) {
	if limit <= 0 {
		limit = 30
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, run_id, node_id, node_revision, target, runner_id,
			address_family, rule_version, status, latency_ms, http_status,
			exit_evidence, reason_code, reason_detail, checked_at, expires_at
		FROM probe_results
		WHERE node_id = ?
		ORDER BY id DESC LIMIT ?`, nodeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.ProbeResult
	for rows.Next() {
		r, err := scanProbeResult(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	if out == nil {
		out = []domain.ProbeResult{}
	}
	return out, rows.Err()
}

// PruneOldHistory removes probe results and snapshots older than retentionDays.
func (s *Store) PruneOldHistory(ctx context.Context, retentionDays int) error {
	if retentionDays <= 0 {
		retentionDays = 30
	}
	cutoff := formatTime(time.Now().UTC().AddDate(0, 0, -retentionDays))
	// Keep the latest probe result per (node_id, target), delete older ones beyond cutoff
	_, err := s.db.ExecContext(ctx, `
		DELETE FROM probe_results
		WHERE checked_at < ?
		  AND id NOT IN (SELECT MAX(id) FROM probe_results GROUP BY node_id, target)`, cutoff)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		DELETE FROM source_snapshots
		WHERE created_at < ?
		  AND id NOT IN (SELECT MAX(id) FROM source_snapshots GROUP BY source_id)`, cutoff)
	return err
}

func scanProbeResult(r scannable) (*domain.ProbeResult, error) {
	var p domain.ProbeResult
	var target, status, checkedStr, expiresStr string
	var latency sql.NullInt64

	err := r.Scan(
		&p.ID, &p.RunID, &p.NodeID, &p.NodeRevision, &target, &p.RunnerID,
		&p.AddressFamily, &p.RuleVersion, &status, &latency, &p.HTTPStatus,
		&p.ExitEvidence, &p.ReasonCode, &p.ReasonDetail, &checkedStr, &expiresStr,
	)
	if err != nil {
		return nil, err
	}
	p.Target = domain.ProbeTarget(target)
	p.Status = domain.ProbeStatus(status)
	p.LatencyMS = intPtr(latency)
	p.CheckedAt = parseTime(checkedStr)
	p.ExpiresAt = parseTime(expiresStr)
	return &p, nil
}
