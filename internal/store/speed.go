package store

import (
	"context"

	"linkdeck/internal/domain"
)

// SaveSpeedResult persists a single download speed measurement.
func (s *Store) SaveSpeedResult(ctx context.Context, r *domain.SpeedResult) error {
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO speed_results (
			run_id, node_id, node_revision, status, bytes, duration_ms,
			speed_mbps, speed_megabits, error_detail, tested_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.RunID, r.NodeID, r.NodeRevision, r.Status, r.Bytes, r.DurationMS,
		r.SpeedMBps, r.SpeedMegabits, r.ErrorDetail, formatTime(r.TestedAt),
	)
	if err != nil {
		return err
	}
	if id, err := res.LastInsertId(); err == nil {
		r.ID = id
	}
	return nil
}

// LatestSpeedResultsMap returns the most recent speed measurement per node_id.
func (s *Store) LatestSpeedResultsMap(ctx context.Context) (map[string]*domain.SpeedResult, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT sr.id, sr.run_id, sr.node_id, sr.node_revision, sr.status,
			sr.bytes, sr.duration_ms, sr.speed_mbps, sr.speed_megabits,
			sr.error_detail, sr.tested_at
		FROM speed_results sr
		INNER JOIN (
			SELECT node_id, MAX(id) AS max_id FROM speed_results GROUP BY node_id
		) latest ON sr.id = latest.max_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]*domain.SpeedResult)
	for rows.Next() {
		var r domain.SpeedResult
		var testedStr string
		if err := rows.Scan(
			&r.ID, &r.RunID, &r.NodeID, &r.NodeRevision, &r.Status,
			&r.Bytes, &r.DurationMS, &r.SpeedMBps, &r.SpeedMegabits,
			&r.ErrorDetail, &testedStr,
		); err != nil {
			return nil, err
		}
		r.TestedAt = parseTime(testedStr)
		cp := r
		out[r.NodeID] = &cp
	}
	return out, rows.Err()
}
