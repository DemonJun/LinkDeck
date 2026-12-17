export type SourceType = 'url' | 'text' | 'manual'
export type ParserType = 'auto' | 'uri' | 'mihomo' | 'surge'
export type SourceStatus = 'pending' | 'synced' | 'low_quota' | 'error'
export type ProbeTarget = 'base' | 'chatgpt_web' | 'gemini_web'
export type ProbeStatus = 'pass' | 'fail' | 'unknown' | 'stale'
export type ClientFormat = 'surge' | 'loon' | 'sing-box' | 'mihomo'
export type FeedScope = 'base' | 'gpt' | 'gem' | 'ai'
export type JobStatus = 'pending' | 'running' | 'success' | 'failed'

export interface Source {
  id: number
  name: string
  type: SourceType
  parser: ParserType
  masked_host: string
  node_prefix: string
  tags: string[]
  interval_minutes: number
  paused: boolean
  speed_test_enabled: boolean
  status: SourceStatus
  last_error?: string
  active_node_count: number
  upload_bytes: number | null
  download_bytes: number | null
  total_bytes: number | null
  expire_at: string | null
  raw_userinfo?: string
  userinfo_sampled_at: string | null
  is_expired: boolean
  is_over_quota: boolean
  last_synced_at: string | null
  last_attempted_at: string | null
  created_at: string
  updated_at: string
}

export interface SourceSnapshot {
  id: number
  source_id: number
  content_sha: string
  success: boolean
  raw_count: number
  parsed_count: number
  skipped_count: number
  active_count: number
  added_count: number
  removed_count: number
  changed_count: number
  error_message?: string
  raw_userinfo?: string
  skip_reasons?: string[]
  created_at: string
}

export interface ProbeResultView {
  status: ProbeStatus
  raw_status: ProbeStatus
  latency_ms: number | null
  http_status?: number
  runner_id: string
  address_family: string
  rule_version: string
  exit_evidence?: string
  reason_code?: string
  reason_detail?: string
  checked_at: string | null
  expires_at: string | null
  stale_reason?: string
}

export interface ProbeResult {
  id: number
  run_id: string
  node_id: string
  node_revision: number
  target: ProbeTarget
  runner_id: string
  address_family: string
  rule_version: string
  status: ProbeStatus
  latency_ms: number | null
  http_status?: number
  exit_evidence?: string
  reason_code?: string
  reason_detail?: string
  checked_at: string
  expires_at: string
}

export interface SpeedResultView {
  status: 'pass' | 'fail' | 'stale'
  bytes: number
  duration_ms: number
  speed_mbps: number
  speed_megabits: number
  error_detail?: string
  tested_at: string | null
}

export interface NodeItem {
  id: string
  revision: number
  fingerprint: string
  name: string
  original_name: string
  region: string
  protocol: string
  server_masked: string
  port: number
  revoked: boolean
  revoked_at?: string | null
  revoke_reason?: string
  source_ids: number[]
  source_names: string[]
  enabled: boolean
  speed_test_eligible: boolean
  base_result: ProbeResultView
  chatgpt_result: ProbeResultView
  gemini_result: ProbeResultView
  speed_result: SpeedResultView | null
  latency_ms: number | null
  last_checked_at: string | null
}

export interface Release {
  id: number
  seq: number
  version: string
  snapshot_rev: number
  candidate_hash: string
  runner_id: string
  address_family: string
  rule_version: string
  note?: string
  members: Record<ClientFormat, Record<FeedScope, string[]>>
  is_active: boolean
  published_at: string
}

export interface FeedToken {
  id: number
  name: string
  prefix: string
  allowed_formats: ClientFormat[]
  allowed_scopes: FeedScope[]
  revoked: boolean
  revoked_at?: string | null
  expires_at?: string | null
  last_used_at?: string | null
  created_at: string
}

export interface Job {
  id: string
  type: string
  target_ref: string
  status: JobStatus
  progress: number
  total: number
  summary: string
  error?: string
  created_at: string
  updated_at: string
  completed_at?: string | null
}

export interface AuditEvent {
  id: number
  kind: string
  title: string
  detail: string
  created_at: string
}

export interface DashboardData {
  snapshot_rev: number
  candidate_hash: string
  has_changes: boolean
  running_jobs: number
  active_release: Release | null
  enabled_sources: number
  total_sources: number
  enabled_nodes: number
  base_pass: number
  gpt_eligible: number
  gem_eligible: number
  todo_nodes: number
  expiring_sources: Source[]
  error_sources: Source[]
  sources: Source[]
  events: AuditEvent[]
}

export interface NodeEligibility {
  node_id: string
  name: string
  original_name: string
  region: string
  protocol: string
  source_names: string[]
  included: boolean
  reason_code: string
  reason_text: string
}

export interface DiffSummary {
  has_baseline: boolean
  added_ids: string[]
  removed_ids: string[]
  added_names: string[]
  removed_names: string[]
  summary_text: string
}

export interface PreviewResponse {
  snapshot_rev: number
  candidate_hash: string
  runner_id: string
  address_family: string
  rule_version: string
  running_jobs: number
  deliverable: boolean
  block_reason?: string
  active_release: Release | null
  has_changes: boolean
  matrix: Record<ClientFormat, Record<FeedScope, string[]>>
  counts: Record<ClientFormat, Record<FeedScope, number>>
  selected_format: ClientFormat
  selected_scope: FeedScope
  diff: DiffSummary
  eligibility: NodeEligibility[]
  masked_preview: string
  pull_path_hint: string
}

export interface SystemInfo {
  version: string
  go_version: string
  runner_id: string
  address_family: string
  rule_version: string
  runner_mode: string
  mihomo_bin: string
  singbox_bin: string
  static_mode: string
  auth_enabled: boolean
  dist_separate: boolean
  public_base_url: string
  base_ttl_minutes: number
  web_ttl_hours: number
  retention_days: number
}

export interface RelayConfig {
  enabled: boolean
  listen_host: string
  advertise_host: string
  port_start: number
  port_end: number
  listener_type: 'mixed' | 'socks'
  auto_reload: boolean
  source_ids: number[]
  auth_enabled: boolean
  auth_username?: string
  auth_password?: string
  updated_at: string
}

export interface RelayBindingView {
  node_id: string
  port: number
  enabled: boolean
  active: boolean
  name: string
  original_name: string
  region: string
  protocol: string
  source_ids: number[]
  source_names: string[]
  latency_ms: number | null
  base_status: ProbeStatus
  gpt_status: ProbeStatus
  gem_status: ProbeStatus
  speed_result?: SpeedResultView | null
  proxy_addr: string
  http_proxy_addr: string
}

export interface RelayStatus {
  running: boolean
  pid: number
  started_at: string | null
  last_reload_at: string | null
  last_error?: string
  active_ports: number
  total_bindings: number
  gpt_active_ports: number
  gem_active_ports: number
  effective_host: string
  mihomo_available: boolean
  config: RelayConfig
  bindings: RelayBindingView[]
}

export interface ProbeSettings {
  gemini_embed_enabled: boolean
  gemini_embed_model: string
  has_gemini_api_key: boolean
  gemini_api_key_masked?: string
  schedule_enabled: boolean
  schedule_time: string
  schedule_last_run_at: string | null
  schedule_next_run_at: string | null
}
