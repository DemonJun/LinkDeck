package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"linkdeck/internal/domain"
)

// DefaultRelayConfig returns safe LAN-ready defaults for the permanent Mihomo relay gateway.
func DefaultRelayConfig() domain.RelayConfig {
	return domain.RelayConfig{
		Enabled:       false,
		ListenHost:    "0.0.0.0",
		AdvertiseHost: "",
		PortStart:     20000,
		PortEnd:       20999,
		ListenerType:  "mixed",
		AutoReload:    true,
		SourceIDs:     []int64{},
		AuthEnabled:   false,
		UpdatedAt:     time.Now().UTC(),
	}
}

// GetRelayConfig reads the singleton relay gateway configuration, creating defaults if absent.
func (s *Store) GetRelayConfig(ctx context.Context) (domain.RelayConfig, error) {
	var cfg domain.RelayConfig
	var enabled, autoReload, authEnabled int
	var sourceIDsJSON, updatedAt string

	err := s.db.QueryRowContext(ctx, `
		SELECT enabled, listen_host, advertise_host, port_start, port_end, listener_type,
		       auto_reload, source_ids_json, auth_enabled, auth_username, auth_password, updated_at
		FROM relay_config
		WHERE id = 1
	`).Scan(
		&enabled, &cfg.ListenHost, &cfg.AdvertiseHost, &cfg.PortStart, &cfg.PortEnd, &cfg.ListenerType,
		&autoReload, &sourceIDsJSON, &authEnabled, &cfg.AuthUsername, &cfg.AuthPassword, &updatedAt,
	)
	if err == sql.ErrNoRows {
		def := DefaultRelayConfig()
		if saveErr := s.SaveRelayConfig(ctx, def); saveErr != nil {
			return def, saveErr
		}
		return def, nil
	}
	if err != nil {
		return domain.RelayConfig{}, err
	}

	cfg.Enabled = enabled == 1
	cfg.AutoReload = autoReload == 1
	cfg.AuthEnabled = authEnabled == 1
	cfg.SourceIDs = []int64{}
	_ = json.Unmarshal([]byte(sourceIDsJSON), &cfg.SourceIDs)
	if cfg.SourceIDs == nil {
		cfg.SourceIDs = []int64{}
	}
	cfg.UpdatedAt = parseTime(updatedAt)
	if cfg.ListenHost == "" {
		cfg.ListenHost = "0.0.0.0"
	}
	if cfg.ListenerType == "" {
		cfg.ListenerType = "mixed"
	}
	if cfg.PortStart <= 0 {
		cfg.PortStart = 20000
	}
	if cfg.PortEnd < cfg.PortStart {
		cfg.PortEnd = cfg.PortStart + 999
	}
	return cfg, nil
}

// SaveRelayConfig upserts the singleton relay gateway configuration.
func (s *Store) SaveRelayConfig(ctx context.Context, cfg domain.RelayConfig) error {
	if cfg.SourceIDs == nil {
		cfg.SourceIDs = []int64{}
	}
	srcJSON, err := json.Marshal(cfg.SourceIDs)
	if err != nil {
		return err
	}
	now := formatTime(time.Now().UTC())
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO relay_config (
			id, enabled, listen_host, advertise_host, port_start, port_end, listener_type,
			auto_reload, source_ids_json, auth_enabled, auth_username, auth_password, updated_at
		) VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			enabled = excluded.enabled,
			listen_host = excluded.listen_host,
			advertise_host = excluded.advertise_host,
			port_start = excluded.port_start,
			port_end = excluded.port_end,
			listener_type = excluded.listener_type,
			auto_reload = excluded.auto_reload,
			source_ids_json = excluded.source_ids_json,
			auth_enabled = excluded.auth_enabled,
			auth_username = excluded.auth_username,
			auth_password = excluded.auth_password,
			updated_at = excluded.updated_at
	`,
		boolInt(cfg.Enabled), cfg.ListenHost, cfg.AdvertiseHost, cfg.PortStart, cfg.PortEnd, cfg.ListenerType,
		boolInt(cfg.AutoReload), string(srcJSON), boolInt(cfg.AuthEnabled), cfg.AuthUsername, cfg.AuthPassword, now,
	)
	return err
}

// ListRelayBindings returns all persisted node->port bindings ordered by port ascending.
func (s *Store) ListRelayBindings(ctx context.Context) ([]domain.RelayBinding, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT node_id, port, enabled, created_at, updated_at
		FROM relay_bindings
		ORDER BY port ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]domain.RelayBinding, 0)
	for rows.Next() {
		var b domain.RelayBinding
		var enabled int
		var createdAt, updatedAt string
		if err := rows.Scan(&b.NodeID, &b.Port, &enabled, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		b.Enabled = enabled == 1
		b.CreatedAt = parseTime(createdAt)
		b.UpdatedAt = parseTime(updatedAt)
		out = append(out, b)
	}
	return out, rows.Err()
}

// UpsertRelayBinding persists or updates a sticky node->port mapping.
func (s *Store) UpsertRelayBinding(ctx context.Context, b domain.RelayBinding) error {
	now := formatTime(time.Now().UTC())
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO relay_bindings (node_id, port, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(node_id) DO UPDATE SET
			port = excluded.port,
			enabled = excluded.enabled,
			updated_at = excluded.updated_at
	`, b.NodeID, b.Port, boolInt(b.Enabled), now, now)
	return err
}

// SetRelayBindingEnabled toggles a single node's relay port binding.
func (s *Store) SetRelayBindingEnabled(ctx context.Context, nodeID string, enabled bool) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE relay_bindings SET enabled = ?, updated_at = ? WHERE node_id = ?
	`, boolInt(enabled), formatTime(time.Now().UTC()), nodeID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteRelayBinding removes a single node's port binding.
func (s *Store) DeleteRelayBinding(ctx context.Context, nodeID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM relay_bindings WHERE node_id = ?`, nodeID)
	return err
}

// ClearRelayBindings removes all bindings (used when user changes port range and reallocates).
func (s *Store) ClearRelayBindings(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM relay_bindings`)
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
