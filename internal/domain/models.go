package domain

import "time"

// SourceType identifies how a subscription source supplies nodes.
type SourceType string

const (
	SourceTypeURL    SourceType = "url"
	SourceTypeText   SourceType = "text"
	SourceTypeManual SourceType = "manual"
)

// ParserType controls how raw content is decoded.
type ParserType string

const (
	ParserAuto   ParserType = "auto"
	ParserURI    ParserType = "uri"
	ParserMihomo ParserType = "mihomo"
	ParserSurge  ParserType = "surge"
)

// SourceStatus represents the last sync outcome.
type SourceStatus string

const (
	SourceStatusPending SourceStatus = "pending"
	SourceStatusSynced  SourceStatus = "synced"
	SourceStatusLow     SourceStatus = "low_quota"
	SourceStatusError   SourceStatus = "error"
)

// ProbeTarget identifies a verification dimension.
type ProbeTarget string

const (
	TargetBase       ProbeTarget = "base"
	TargetChatGPTWeb ProbeTarget = "chatgpt_web"
	TargetGeminiWeb  ProbeTarget = "gemini_web"
)

// ProbeStatus represents the verification state of a node on a target.
type ProbeStatus string

const (
	ProbePass    ProbeStatus = "pass"
	ProbeFail    ProbeStatus = "fail"
	ProbeUnknown ProbeStatus = "unknown"
	ProbeStale   ProbeStatus = "stale"
)

// ClientFormat identifies a supported client distribution format.
type ClientFormat string

const (
	FormatSurge   ClientFormat = "surge"
	FormatLoon    ClientFormat = "loon"
	FormatSingBox ClientFormat = "sing-box"
	FormatMihomo  ClientFormat = "mihomo"
)

var AllFormats = []ClientFormat{FormatSurge, FormatLoon, FormatSingBox, FormatMihomo}

// FeedScope identifies the capability subset in a client feed.
type FeedScope string

const (
	ScopeBase FeedScope = "base"
	ScopeGPT  FeedScope = "gpt"
	ScopeGem  FeedScope = "gem"
	ScopeAI   FeedScope = "ai" // Relay capability intersection: ChatGPT + Gemini
)

var AllScopes = []FeedScope{ScopeBase, ScopeGPT, ScopeGem, ScopeAI}

// Protocol enumerates canonical proxy protocol identifiers.
type Protocol string

const (
	ProtoSS        Protocol = "SS"
	ProtoTrojan    Protocol = "Trojan"
	ProtoVLESS     Protocol = "VLESS"
	ProtoVMess     Protocol = "VMess"
	ProtoHysteria2 Protocol = "Hysteria2"
	ProtoAnyTLS    Protocol = "AnyTLS"
	ProtoSOCKS5    Protocol = "SOCKS5"
)

// JobStatus represents an async background job state.
type JobStatus string

const (
	JobPending JobStatus = "pending"
	JobRunning JobStatus = "running"
	JobSuccess JobStatus = "success"
	JobFailed  JobStatus = "failed"
)

// Source is a configured subscription URL, imported text, or manual node collection.
type Source struct {
	ID              int64        `json:"id"`
	Name            string       `json:"name"`
	Type            SourceType   `json:"type"`
	Parser          ParserType   `json:"parser"`
	MaskedHost      string              `json:"masked_host"`
	NodePrefix      string              `json:"node_prefix"`
	Tags            []string            `json:"tags"`
	DNSPolicy       map[string][]string `json:"-"` // Safe validated proxy-server-nameserver-policy (domain -> DoH/DNS URLs)
	IntervalMinutes  int                 `json:"interval_minutes"` // 0 = manual only
	Paused           bool                `json:"paused"`
	SpeedTestEnabled bool                `json:"speed_test_enabled"`
	Status           SourceStatus        `json:"status"`
	LastError       string       `json:"last_error,omitempty"`
	ActiveNodeCount int          `json:"active_node_count"`

	// Quota metadata from Subscription-Userinfo (nil means upstream did not provide it)
	UploadBytes       *int64     `json:"upload_bytes"`
	DownloadBytes     *int64     `json:"download_bytes"`
	TotalBytes        *int64     `json:"total_bytes"`
	ExpireAt          *time.Time `json:"expire_at"`
	RawUserinfo       string     `json:"raw_userinfo,omitempty"`
	UserinfoSampledAt *time.Time `json:"userinfo_sampled_at"`
	IsExpired         bool       `json:"is_expired"`
	IsOverQuota       bool       `json:"is_over_quota"`

	LastSyncedAt    *time.Time `json:"last_synced_at"`
	LastAttemptedAt *time.Time `json:"last_attempted_at"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`

	// Internal encrypted fields (never serialized to JSON)
	URLEncrypted     string `json:"-"`
	PayloadEncrypted string `json:"-"`
}

// SourceSnapshot records every sync attempt and its parse statistics.
type SourceSnapshot struct {
	ID            int64      `json:"id"`
	SourceID      int64      `json:"source_id"`
	ContentSHA    string     `json:"content_sha"`
	Success       bool       `json:"success"`
	RawCount      int        `json:"raw_count"`
	ParsedCount   int        `json:"parsed_count"`
	SkippedCount  int        `json:"skipped_count"`
	ActiveCount   int        `json:"active_count"`
	AddedCount    int        `json:"added_count"`
	RemovedCount  int        `json:"removed_count"`
	ChangedCount  int        `json:"changed_count"`
	ErrorMessage  string     `json:"error_message,omitempty"`
	RawUserinfo   string     `json:"raw_userinfo,omitempty"`
	SkipReasons   []string   `json:"skip_reasons,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

// NodeParams stores normalized, non-secret & secret-encrypted routing parameters.
// Stored encrypted in DB; only safe metadata is exposed via admin API.
type NodeParams struct {
	Protocol   Protocol          `json:"protocol"`
	Server     string            `json:"server"`
	Port       int               `json:"port"`
	Username   string            `json:"username,omitempty"`
	Password   string            `json:"password,omitempty"`
	UUID       string            `json:"uuid,omitempty"`
	Method     string            `json:"method,omitempty"` // SS cipher / VMess security
	AlterID    int               `json:"alter_id,omitempty"`
	Flow       string            `json:"flow,omitempty"`       // VLESS flow e.g. xtls-rprx-vision
	Network    string            `json:"network,omitempty"`    // tcp, ws, grpc, http, httpupgrade
	TLS        bool              `json:"tls,omitempty"`
	SNI        string            `json:"sni,omitempty"`
	ALPN       []string          `json:"alpn,omitempty"`
	Fingerprint string           `json:"fingerprint,omitempty"`
	SkipCert   bool              `json:"skip_cert,omitempty"`
	WSPath     string            `json:"ws_path,omitempty"`
	WSHost     string            `json:"ws_host,omitempty"`
	GRPCService string           `json:"grpc_service,omitempty"`
	RealityPK  string            `json:"reality_pk,omitempty"`
	RealitySID string            `json:"reality_sid,omitempty"`
	Obfs       string            `json:"obfs,omitempty"`
	ObfsPass   string            `json:"obfs_pass,omitempty"`
	Plugin     string            `json:"plugin,omitempty"`
	PluginOpts map[string]string `json:"plugin_opts,omitempty"`
}

// Node is a canonical route identity separated from source entry rows.
type Node struct {
	ID              string     `json:"id"`
	Revision        int        `json:"revision"`
	Fingerprint     string     `json:"fingerprint"`
	Name            string     `json:"name"`
	OriginalName    string     `json:"original_name"`
	Region          string     `json:"region"`
	Protocol        Protocol   `json:"protocol"`
	ServerMasked    string     `json:"server_masked"`
	Port            int        `json:"port"`
	Revoked         bool       `json:"revoked"`
	RevokedAt       *time.Time `json:"revoked_at,omitempty"`
	RevokeReason    string     `json:"revoke_reason,omitempty"`
	ParamsEncrypted string     `json:"-"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`

	// Enriched view fields
	SourceIDs         []int64          `json:"source_ids"`
	SourceNames       []string         `json:"source_names"`
	Enabled           bool             `json:"enabled"` // true if >=1 non-paused active source & not revoked
	SpeedTestEligible bool             `json:"speed_test_eligible"`
	BaseResult        *ProbeResultView `json:"base_result"`
	ChatGPTResult     *ProbeResultView `json:"chatgpt_result"`
	GeminiResult      *ProbeResultView `json:"gemini_result"`
	SpeedResult       *SpeedResultView `json:"speed_result"`
	LatencyMS         *int             `json:"latency_ms"`
	LastCheckedAt     *time.Time       `json:"last_checked_at"`
}

// SpeedResult records a manual download speed benchmark for an alive node.
type SpeedResult struct {
	ID            int64     `json:"id"`
	RunID         string    `json:"run_id"`
	NodeID        string    `json:"node_id"`
	NodeRevision  int       `json:"node_revision"`
	Status        string    `json:"status"` // pass | fail
	Bytes         int64     `json:"bytes"`
	DurationMS    int       `json:"duration_ms"`
	SpeedMBps     float64   `json:"speed_mbps"`      // MB/s
	SpeedMegabits float64   `json:"speed_megabits"`  // Mbps
	ErrorDetail   string    `json:"error_detail,omitempty"`
	TestedAt      time.Time `json:"tested_at"`
}

// SpeedResultView is the revision-aware speed result attached to a Node.
type SpeedResultView struct {
	Status        string     `json:"status"` // pass | fail | stale
	Bytes         int64      `json:"bytes"`
	DurationMS    int        `json:"duration_ms"`
	SpeedMBps     float64    `json:"speed_mbps"`     // MB/s
	SpeedMegabits float64    `json:"speed_megabits"` // Mbps
	ErrorDetail   string     `json:"error_detail,omitempty"`
	TestedAt      *time.Time `json:"tested_at"`
}

// ProbeResult records a single verification attempt for (node_id, node_revision, target).
type ProbeResult struct {
	ID            int64       `json:"id"`
	RunID         string      `json:"run_id"`
	NodeID        string      `json:"node_id"`
	NodeRevision  int         `json:"node_revision"`
	Target        ProbeTarget `json:"target"`
	RunnerID      string      `json:"runner_id"`
	AddressFamily string      `json:"address_family"`
	RuleVersion   string      `json:"rule_version"`
	Status        ProbeStatus `json:"status"`
	LatencyMS     *int        `json:"latency_ms"`
	HTTPStatus    int         `json:"http_status,omitempty"`
	ExitEvidence  string      `json:"exit_evidence,omitempty"`
	ReasonCode    string      `json:"reason_code,omitempty"`
	ReasonDetail  string      `json:"reason_detail,omitempty"`
	CheckedAt     time.Time   `json:"checked_at"`
	ExpiresAt     time.Time   `json:"expires_at"`
}

// ProbeResultView is the dynamically evaluated probe result (accounting for TTL, revision, rule version).
type ProbeResultView struct {
	Status          ProbeStatus `json:"status"`
	RawStatus       ProbeStatus `json:"raw_status"`
	LatencyMS       *int        `json:"latency_ms"`
	HTTPStatus      int         `json:"http_status,omitempty"`
	RunnerID        string      `json:"runner_id"`
	AddressFamily   string      `json:"address_family"`
	RuleVersion     string      `json:"rule_version"`
	ExitEvidence    string      `json:"exit_evidence,omitempty"`
	ReasonCode      string      `json:"reason_code,omitempty"`
	ReasonDetail    string      `json:"reason_detail,omitempty"`
	CheckedAt       *time.Time  `json:"checked_at"`
	ExpiresAt       *time.Time  `json:"expires_at"`
	StaleReason     string      `json:"stale_reason,omitempty"`
}

// Release represents an immutable atomic publication across all 4 clients and 3 scopes.
type Release struct {
	ID            int64                                  `json:"id"`
	Seq           int                                    `json:"seq"`
	Version       string                                 `json:"version"` // R-001, R-002...
	SnapshotRev   int64                                  `json:"snapshot_rev"`
	CandidateHash string                                 `json:"candidate_hash"`
	RunnerID      string                                 `json:"runner_id"`
	AddressFamily string                                 `json:"address_family"`
	RuleVersion   string                                 `json:"rule_version"`
	Note          string                                 `json:"note,omitempty"`
	Members       map[ClientFormat]map[FeedScope][]string `json:"members"`
	IsActive      bool                                   `json:"is_active"`
	PublishedAt   time.Time                              `json:"published_at"`
}

// ReleaseArtifact stores the pre-rendered payload for a specific (release, format, scope).
type ReleaseArtifact struct {
	ID          int64        `json:"id"`
	ReleaseID   int64        `json:"release_id"`
	Format      ClientFormat `json:"format"`
	Scope       FeedScope    `json:"scope"`
	ContentType string       `json:"content_type"`
	PayloadEnc  string       `json:"-"` // Encrypted at rest because it contains real client credentials
	MaskedBody  string       `json:"masked_body"`
	ETag        string       `json:"etag"`
	NodeCount   int          `json:"node_count"`
	NodeIDs     []string     `json:"node_ids"`
}

// FeedToken is a per-device private pull credential.
type FeedToken struct {
	ID             int64          `json:"id"`
	Name           string         `json:"name"`
	Prefix         string         `json:"prefix"` // Safe display prefix e.g. ld_9a8b...
	TokenHash      string         `json:"-"`      // SHA-256 hex digest
	AllowedFormats []ClientFormat `json:"allowed_formats"`
	AllowedScopes  []FeedScope    `json:"allowed_scopes"`
	Revoked        bool           `json:"revoked"`
	RevokedAt      *time.Time     `json:"revoked_at,omitempty"`
	ExpiresAt      *time.Time     `json:"expires_at,omitempty"`
	LastUsedAt     *time.Time     `json:"last_used_at,omitempty"`
	CreatedAt      time.Time      `json:"created_at"`
}

// Job tracks asynchronous sync/probe operations returned as 202 Accepted.
type Job struct {
	ID          string    `json:"id"`
	Type        string    `json:"type"` // source_sync | probe_run
	TargetRef   string    `json:"target_ref"`
	IdempKey    string    `json:"idempotency_key,omitempty"`
	Status      JobStatus `json:"status"`
	Progress    int       `json:"progress"`
	Total       int       `json:"total"`
	Summary     string    `json:"summary"`
	Error       string    `json:"error,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

// AuditEvent is a human-readable operational timeline entry.
type AuditEvent struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Detail    string    `json:"detail"`
	CreatedAt time.Time `json:"created_at"`
}

// RelayConfig stores persistent configuration for the local Mihomo per-node relay gateway.
type RelayConfig struct {
	Enabled       bool      `json:"enabled"`
	ListenHost    string    `json:"listen_host"`    // e.g. 0.0.0.0 or 127.0.0.1
	AdvertiseHost string    `json:"advertise_host"` // Host/IP placed into generated relay subscriptions (auto-detected if empty)
	PortStart     int       `json:"port_start"`     // Default 20000
	PortEnd       int       `json:"port_end"`       // Default 20999
	ListenerType  string    `json:"listener_type"`  // mixed | socks
	AutoReload    bool      `json:"auto_reload"`    // Automatically hot-reload Mihomo when alive nodes change
	SourceIDs     []int64   `json:"source_ids"`     // Empty = all enabled sources
	AuthEnabled   bool      `json:"auth_enabled"`   // Optional SOCKS5/HTTP auth (default false for LAN)
	AuthUsername  string    `json:"auth_username,omitempty"`
	AuthPassword  string    `json:"auth_password,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// RelayBinding persistently maps a canonical node_id to a fixed local proxy port.
type RelayBinding struct {
	NodeID    string    `json:"node_id"`
	Port      int       `json:"port"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// RelayBindingView enriches a RelayBinding with live node status and copyable proxy address.
type RelayBindingView struct {
	NodeID        string           `json:"node_id"`
	Port          int              `json:"port"`
	Enabled       bool             `json:"enabled"`
	Active        bool             `json:"active"` // true if currently listening in the running Mihomo instance
	Name          string           `json:"name"`
	OriginalName  string           `json:"original_name"`
	Region        string           `json:"region"`
	Protocol      Protocol         `json:"protocol"`
	SourceIDs     []int64          `json:"source_ids"`
	SourceNames   []string         `json:"source_names"`
	LatencyMS     *int             `json:"latency_ms"`
	BaseStatus    ProbeStatus      `json:"base_status"`
	GPTStatus     ProbeStatus      `json:"gpt_status"`
	GemStatus     ProbeStatus      `json:"gem_status"`
	SpeedResult   *SpeedResultView `json:"speed_result"`
	ProxyAddr     string           `json:"proxy_addr"` // e.g. socks5://10.10.10.2:20001
	HTTPProxyAddr string           `json:"http_proxy_addr"`
}

// RelayStatus describes the runtime state of the permanent Mihomo relay daemon and its port table.
type RelayStatus struct {
	Running           bool               `json:"running"`
	PID               int                `json:"pid"`
	StartedAt         *time.Time         `json:"started_at"`
	LastReloadAt      *time.Time         `json:"last_reload_at"`
	LastError         string             `json:"last_error,omitempty"`
	ActivePorts       int                `json:"active_ports"`
	TotalBindings     int                `json:"total_bindings"`
	GPTActivePorts    int                `json:"gpt_active_ports"`
	GemActivePorts    int                `json:"gem_active_ports"`
	EffectiveHost     string             `json:"effective_host"` // Resolved advertise host used in relay subscriptions
	MihomoAvailable   bool               `json:"mihomo_available"`
	Config            RelayConfig        `json:"config"`
	Bindings          []RelayBindingView `json:"bindings"`
}
