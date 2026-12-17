package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"linkdeck/internal/domain"
)

// ParsedNodeInput is the normalized input to ReconcileSourceNodes.
type ParsedNodeInput struct {
	Fingerprint     string
	RouteKey        string
	Name            string
	OriginalName    string
	Region          string
	Protocol        domain.Protocol
	ServerMasked    string
	Port            int
	ParamsEncrypted string
}

// ReconcileStats summarizes changes applied during a source snapshot reconciliation.
type ReconcileStats struct {
	Added   int
	Removed int
	Changed int
	Active  int
}

// ReconcileSourceNodes atomically reconciles a source's parsed nodes against the DB.
//   - Identical fingerprint: keeps node ID & revision & probe history; updates display name if changed.
//   - Same route_key within same source with different fingerprint (credential/transport rotation):
//     updates node in-place and increments revision so old probe results immediately become STALE!
//   - Missing nodes require 2 consecutive successful snapshots missing (miss_count >= 2) before deactivation,
//     unless forceRemove is true (explicit admin action).
func (s *Store) ReconcileSourceNodes(ctx context.Context, sourceID int64, items []ParsedNodeInput, forceRemove bool) (ReconcileStats, error) {
	var stats ReconcileStats
	now := time.Now().UTC()
	nowStr := formatTime(now)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return stats, err
	}
	defer func() { _ = tx.Rollback() }()

	// Load existing links for this source
	type existingLink struct {
		nodeID      string
		fingerprint string
		routeKey    string
		active      bool
		missCount   int
	}
	existingByNode := make(map[string]existingLink)
	existingByRoute := make(map[string]existingLink)

	rows, err := tx.QueryContext(ctx, `
		SELECT sn.node_id, n.fingerprint, n.route_key, sn.active, sn.miss_count
		FROM source_nodes sn
		JOIN nodes n ON n.id = sn.node_id
		WHERE sn.source_id = ?`, sourceID)
	if err != nil {
		return stats, err
	}
	for rows.Next() {
		var l existingLink
		var act int
		if err := rows.Scan(&l.nodeID, &l.fingerprint, &l.routeKey, &act, &l.missCount); err != nil {
			rows.Close()
			return stats, err
		}
		l.active = act != 0
		existingByNode[l.nodeID] = l
		if l.active {
			existingByRoute[l.routeKey] = l
		}
	}
	rows.Close()

	seenNodeIDs := make(map[string]bool, len(items))

	for _, item := range items {
		origName := item.OriginalName
		if origName == "" {
			origName = item.Name
		}

		// 1. Check if canonical node already exists by exact fingerprint
		var nodeID string
		err := tx.QueryRowContext(ctx, `SELECT id FROM nodes WHERE fingerprint = ?`, item.Fingerprint).Scan(&nodeID)
		if err == nil {
			// Exact match: update name/original_name/region without bumping revision (preserves probe history!)
			if _, err := tx.ExecContext(ctx, `
				UPDATE nodes SET name = ?, original_name = ?, region = ?, updated_at = ? WHERE id = ?`,
				item.Name, origName, item.Region, nowStr, nodeID,
			); err != nil {
				return stats, err
			}
			if _, alreadyLinked := existingByNode[nodeID]; !alreadyLinked {
				stats.Added++
			}
		} else if err == sql.ErrNoRows {
			// 2. Check if this source already had an active node with same route_key (credential/transport rotation)
			if prev, ok := existingByRoute[item.RouteKey]; ok && !seenNodeIDs[prev.nodeID] {
				nodeID = prev.nodeID
				// Bump revision and replace fingerprint & encrypted params -> invalidates old probes!
				if _, err := tx.ExecContext(ctx, `
					UPDATE nodes SET
						revision = revision + 1,
						fingerprint = ?,
						name = ?,
						original_name = ?,
						region = ?,
						server_masked = ?,
						port = ?,
						params_encrypted = ?,
						updated_at = ?
					WHERE id = ?`,
					item.Fingerprint, item.Name, origName, item.Region, item.ServerMasked,
					item.Port, item.ParamsEncrypted, nowStr, nodeID,
				); err != nil {
					return stats, err
				}
				stats.Changed++
			} else {
				// 3. Brand new canonical node
				nodeID = makeNodeID(item.Fingerprint)
				// Ensure uniqueness if prefix collides
				var cnt int
				_ = tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM nodes WHERE id = ?`, nodeID).Scan(&cnt)
				if cnt > 0 {
					nodeID = fmt.Sprintf("N-%s", item.Fingerprint[:20])
				}
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO nodes (
						id, revision, fingerprint, route_key, name, original_name, region, protocol,
						server_masked, port, params_encrypted, revoked, created_at, updated_at
					) VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
					nodeID, item.Fingerprint, item.RouteKey, item.Name, origName, item.Region,
					string(item.Protocol), item.ServerMasked, item.Port, item.ParamsEncrypted,
					nowStr, nowStr,
				); err != nil {
					return stats, err
				}
				stats.Added++
			}
		} else {
			return stats, err
		}

		seenNodeIDs[nodeID] = true

		// Upsert source_nodes link (active=1, miss_count=0), keeping original entry name in source_entry_name
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO source_nodes (source_id, node_id, source_entry_name, active, miss_count, first_seen_at, last_seen_at)
			VALUES (?, ?, ?, 1, 0, ?, ?)
			ON CONFLICT(source_id, node_id) DO UPDATE SET
				source_entry_name = excluded.source_entry_name,
				active = 1,
				miss_count = 0,
				last_seen_at = excluded.last_seen_at`,
			sourceID, nodeID, origName, nowStr, nowStr,
		); err != nil {
			return stats, err
		}
	}

	// Handle missing nodes from this source: 2 consecutive successful snapshots required before deactivation
	for nodeID, link := range existingByNode {
		if seenNodeIDs[nodeID] || !link.active {
			continue
		}
		nextMiss := link.missCount + 1
		if forceRemove || nextMiss >= 2 {
			if _, err := tx.ExecContext(ctx, `
				UPDATE source_nodes SET active = 0, miss_count = ? WHERE source_id = ? AND node_id = ?`,
				nextMiss, sourceID, nodeID,
			); err != nil {
				return stats, err
			}
			stats.Removed++
		} else {
			if _, err := tx.ExecContext(ctx, `
				UPDATE source_nodes SET miss_count = ? WHERE source_id = ? AND node_id = ?`,
				nextMiss, sourceID, nodeID,
			); err != nil {
				return stats, err
			}
		}
	}

	// Count currently active nodes for this source
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM source_nodes WHERE source_id = ? AND active = 1`, sourceID).Scan(&stats.Active); err != nil {
		return stats, err
	}

	if err := tx.Commit(); err != nil {
		return stats, err
	}

	if stats.Added > 0 || stats.Removed > 0 || stats.Changed > 0 {
		_, _ = s.BumpSnapshotRev(ctx)
	}
	return stats, nil
}

// GetNode fetches a single canonical node with its source relations and evaluated latest probe results.
func (s *Store) GetNode(ctx context.Context, id string, runnerID, addressFamily, ruleVersion string) (*domain.Node, error) {
	nodes, err := s.listNodesInternal(ctx, id, runnerID, addressFamily, ruleVersion)
	if err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return nil, sql.ErrNoRows
	}
	return &nodes[0], nil
}

// ListNodes returns all canonical nodes that belong to at least one active source_node link,
// enriched with source names, enabled status, and evaluated probe results.
func (s *Store) ListNodes(ctx context.Context, runnerID, addressFamily, ruleVersion string) ([]domain.Node, error) {
	return s.listNodesInternal(ctx, "", runnerID, addressFamily, ruleVersion)
}

func (s *Store) listNodesInternal(ctx context.Context, onlyNodeID, runnerID, addressFamily, ruleVersion string) ([]domain.Node, error) {
	query := `
		SELECT n.id, n.revision, n.fingerprint, n.name, n.original_name, n.region, n.protocol,
			n.server_masked, n.port, n.params_encrypted, n.revoked, n.revoked_at, n.revoke_reason,
			n.created_at, n.updated_at
		FROM nodes n
		WHERE EXISTS (SELECT 1 FROM source_nodes sn WHERE sn.node_id = n.id AND sn.active = 1)`
	var args []any
	if onlyNodeID != "" {
		query = `
			SELECT n.id, n.revision, n.fingerprint, n.name, n.original_name, n.region, n.protocol,
				n.server_masked, n.port, n.params_encrypted, n.revoked, n.revoked_at, n.revoke_reason,
				n.created_at, n.updated_at
			FROM nodes n WHERE n.id = ?`
		args = append(args, onlyNodeID)
	} else {
		query += ` ORDER BY n.name ASC, n.id ASC`
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var out []domain.Node
	nodeIdx := make(map[string]int)

	for rows.Next() {
		var n domain.Node
		var proto, createdStr, updatedStr string
		var revokedInt int
		var revokedAt sql.NullString
		if err := rows.Scan(
			&n.ID, &n.Revision, &n.Fingerprint, &n.Name, &n.OriginalName, &n.Region, &proto,
			&n.ServerMasked, &n.Port, &n.ParamsEncrypted, &revokedInt, &revokedAt, &n.RevokeReason,
			&createdStr, &updatedStr,
		); err != nil {
			rows.Close()
			return nil, err
		}
		if n.OriginalName == "" {
			n.OriginalName = n.Name
		}
		n.Protocol = domain.Protocol(proto)
		n.Revoked = revokedInt != 0
		n.RevokedAt = parseTimePtr(revokedAt)
		n.CreatedAt = parseTime(createdStr)
		n.UpdatedAt = parseTime(updatedStr)
		n.SourceIDs = []int64{}
		n.SourceNames = []string{}
		nodeIdx[n.ID] = len(out)
		out = append(out, n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return []domain.Node{}, nil
	}

	// Attach source memberships, enabled flag, and speed-test eligibility
	sRows, err := s.db.QueryContext(ctx, `
		SELECT sn.node_id, s.id, s.name, s.paused, s.speed_test_enabled
		FROM source_nodes sn
		JOIN sources s ON s.id = sn.source_id
		WHERE sn.active = 1
		ORDER BY s.id ASC`)
	if err != nil {
		return nil, err
	}
	for sRows.Next() {
		var nid, sname string
		var sid int64
		var paused, speedEnabled int
		if err := sRows.Scan(&nid, &sid, &sname, &paused, &speedEnabled); err != nil {
			sRows.Close()
			return nil, err
		}
		if idx, ok := nodeIdx[nid]; ok {
			out[idx].SourceIDs = append(out[idx].SourceIDs, sid)
			out[idx].SourceNames = append(out[idx].SourceNames, sname)
			if paused == 0 && !out[idx].Revoked {
				out[idx].Enabled = true
				if speedEnabled != 0 {
					out[idx].SpeedTestEligible = true
				}
			}
		}
	}
	sRows.Close()

	// Attach latest probe results per (node_id, target) for matching runner & address_family
	latestMap, err := s.LatestProbeResultsMap(ctx, runnerID, addressFamily)
	if err != nil {
		return nil, err
	}
	latestSpeedMap, err := s.LatestSpeedResultsMap(ctx)
	if err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	for i := range out {
		n := &out[i]
		n.BaseResult = evaluateProbeView(latestMap[probeKey{n.ID, domain.TargetBase}], n.Revision, ruleVersion, now)
		n.ChatGPTResult = evaluateProbeView(latestMap[probeKey{n.ID, domain.TargetChatGPTWeb}], n.Revision, ruleVersion, now)
		n.GeminiResult = evaluateProbeView(latestMap[probeKey{n.ID, domain.TargetGeminiWeb}], n.Revision, ruleVersion, now)
		if sr := latestSpeedMap[n.ID]; sr != nil {
			t := sr.TestedAt
			st := sr.Status
			if sr.NodeRevision != n.Revision {
				st = "stale"
			}
			n.SpeedResult = &domain.SpeedResultView{
				Status:        st,
				Bytes:         sr.Bytes,
				DurationMS:    sr.DurationMS,
				SpeedMBps:     sr.SpeedMBps,
				SpeedMegabits: sr.SpeedMegabits,
				ErrorDetail:   sr.ErrorDetail,
				TestedAt:      &t,
			}
		}

		if n.BaseResult.Status == domain.ProbePass {
			n.LatencyMS = n.BaseResult.LatencyMS
		}
		n.LastCheckedAt = maxTimePtr(n.BaseResult.CheckedAt, n.ChatGPTResult.CheckedAt, n.GeminiResult.CheckedAt)
	}
	return out, nil
}

// ListActiveSourceNodeOriginals returns active node IDs and their preserved original names for a source.
func (s *Store) ListActiveSourceNodeOriginals(ctx context.Context, sourceID int64) ([]struct {
	NodeID       string
	OriginalName string
}, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT sn.node_id, COALESCE(NULLIF(sn.source_entry_name, ''), NULLIF(n.original_name, ''), n.name)
		FROM source_nodes sn
		JOIN nodes n ON n.id = sn.node_id
		WHERE sn.source_id = ? AND sn.active = 1
		ORDER BY sn.rowid ASC`, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []struct {
		NodeID       string
		OriginalName string
	}
	for rows.Next() {
		var item struct {
			NodeID       string
			OriginalName string
		}
		if err := rows.Scan(&item.NodeID, &item.OriginalName); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ApplyNodeRenames updates renamed `name`, `original_name`, and `region` without bumping revision (preserving probe history).
func (s *Store) ApplyNodeRenames(ctx context.Context, updates []struct {
	NodeID       string
	Name         string
	OriginalName string
	Region       string
}) error {
	if len(updates) == 0 {
		return nil
	}
	nowStr := formatTime(time.Now().UTC())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	for _, u := range updates {
		if _, err := tx.ExecContext(ctx, `
			UPDATE nodes SET name = ?, original_name = ?, region = ?, updated_at = ? WHERE id = ?`,
			u.Name, u.OriginalName, u.Region, nowStr, u.NodeID,
		); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_, err = s.BumpSnapshotRev(ctx)
	return err
}

// SetNodeRevoked marks or clears explicit revocation on a node and bumps snapshot_rev.
func (s *Store) SetNodeRevoked(ctx context.Context, nodeID string, revoked bool, reason string) error {
	now := time.Now().UTC()
	var revokedAt sql.NullString
	if revoked {
		revokedAt = sql.NullString{String: formatTime(now), Valid: true}
	} else {
		reason = ""
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE nodes SET revoked = ?, revoked_at = ?, revoke_reason = ?, updated_at = ? WHERE id = ?`,
		boolToInt(revoked), revokedAt, reason, formatTime(now), nodeID,
	)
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

func evaluateProbeView(res *domain.ProbeResult, currentRevision int, expectedRuleVersion string, now time.Time) *domain.ProbeResultView {
	if res == nil {
		return &domain.ProbeResultView{
			Status:       domain.ProbeUnknown,
			RawStatus:    domain.ProbeUnknown,
			ReasonCode:   "UNPROBED",
			ReasonDetail: "尚未探测",
		}
	}
	checked := res.CheckedAt
	expires := res.ExpiresAt
	view := &domain.ProbeResultView{
		Status:        res.Status,
		RawStatus:     res.Status,
		LatencyMS:     res.LatencyMS,
		HTTPStatus:    res.HTTPStatus,
		RunnerID:      res.RunnerID,
		AddressFamily: res.AddressFamily,
		RuleVersion:   res.RuleVersion,
		ExitEvidence:  res.ExitEvidence,
		ReasonCode:    res.ReasonCode,
		ReasonDetail:  res.ReasonDetail,
		CheckedAt:     &checked,
		ExpiresAt:     &expires,
	}

	if res.NodeRevision != currentRevision {
		view.Status = domain.ProbeStale
		view.StaleReason = "线路参数或凭据已变更，旧探测失效"
		return view
	}
	if expectedRuleVersion != "" && res.RuleVersion != expectedRuleVersion {
		view.Status = domain.ProbeStale
		view.StaleReason = "探测规则版本已更新，需重新验证"
		return view
	}
	return view
}

func maxTimePtr(ptrs ...*time.Time) *time.Time {
	var best *time.Time
	for _, p := range ptrs {
		if p == nil {
			continue
		}
		if best == nil || p.After(*best) {
			cp := *p
			best = &cp
		}
	}
	return best
}
