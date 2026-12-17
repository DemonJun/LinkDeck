import type {
  AuditEvent,
  ClientFormat,
  DashboardData,
  FeedScope,
  Job,
  NodeItem,
  ParserType,
  PreviewResponse,
  ProbeResult,
  ProbeSettings,
  RelayStatus,
  Source,
  SourceSnapshot,
  SourceType,
  SystemInfo,
} from '@/types'

export class ApiError extends Error {
  status: number
  code: string
  constructor(status: number, code: string, message: string) {
    super(message)
    this.status = status
    this.code = code
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const headers: Record<string, string> = {
    Accept: 'application/json',
    ...(init?.headers as Record<string, string> | undefined),
  }
  if (init?.body && !headers['Content-Type']) {
    headers['Content-Type'] = 'application/json'
  }
  const resp = await fetch(path, {
    credentials: 'same-origin',
    ...init,
    headers,
  })
  const text = await resp.text()
  const data = text ? JSON.parse(text) : null
  if (!resp.ok) {
    throw new ApiError(
      resp.status,
      data?.error || 'request_failed',
      data?.message || `请求失败 (HTTP ${resp.status})`,
    )
  }
  return data as T
}

export const api = {
  // Auth
  authMe: () => request<{ auth_enabled: boolean; authenticated: boolean }>('/api/auth/me'),
  authLogin: (password: string) =>
    request<{ authenticated: boolean }>('/api/auth/login', {
      method: 'POST',
      body: JSON.stringify({ password }),
    }),
  authLogout: () => request<{ authenticated: boolean }>('/api/auth/logout', { method: 'POST' }),

  // Dashboard & System
  getDashboard: () => request<DashboardData>('/api/dashboard'),
  getSystemInfo: () => request<SystemInfo>('/api/system/info'),

  // Sources
  listSources: () => request<{ items: Source[] }>('/api/sources'),
  createSource: (payload: {
    name: string
    type: SourceType
    parser: ParserType
    node_prefix?: string
    speed_test_enabled?: boolean
    url?: string
    payload?: string
    tags?: string[]
    interval_minutes?: number
    sync_now?: boolean
  }) =>
    request<{ source: Source; job?: Job }>('/api/sources', {
      method: 'POST',
      body: JSON.stringify(payload),
    }),
  getSource: (id: number) =>
    request<{ source: Source; snapshots: SourceSnapshot[] }>(`/api/sources/${id}`),
  updateSource: (
    id: number,
    payload: Partial<{
      name: string
      parser: ParserType
      node_prefix: string
      speed_test_enabled: boolean
      url: string
      payload: string
      tags: string[]
      interval_minutes: number
      paused: boolean
    }>,
  ) =>
    request<{ source: Source }>(`/api/sources/${id}`, {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),
  deleteSource: (id: number) =>
    request<{ deleted: boolean }>(`/api/sources/${id}`, { method: 'DELETE' }),
  syncSource: (id: number, forceRemove = false) =>
    request<{ job: Job }>(`/api/sources/${id}/sync`, {
      method: 'POST',
      body: JSON.stringify({ force_remove: forceRemove }),
    }),
  toggleSource: (id: number) =>
    request<{ source: Source }>(`/api/sources/${id}/toggle`, { method: 'POST' }),

  // Nodes & Probes
  listNodes: (params: Record<string, string>) => {
    const qs = new URLSearchParams(params).toString()
    return request<{
      items: NodeItem[]
      total: number
      runner_id: string
      address_family: string
      rule_version: string
      runner_mode: string
    }>(`/api/nodes${qs ? `?${qs}` : ''}`)
  },
  getNode: (id: string) =>
    request<{ node: NodeItem; history: ProbeResult[] }>(`/api/nodes/${encodeURIComponent(id)}`),
  revokeNode: (id: string, revoked: boolean, reason = '') =>
    request<{ revoked: boolean }>(`/api/nodes/${encodeURIComponent(id)}/revoke`, {
      method: 'POST',
      body: JSON.stringify({ revoked, reason }),
    }),
  triggerProbeRun: (nodeIds: string[]) =>
    request<{ job: Job }>('/api/probe-runs', {
      method: 'POST',
      body: JSON.stringify({ node_ids: nodeIds }),
    }),
  triggerSpeedRun: (nodeIds: string[]) =>
    request<{ job: Job }>('/api/speed-runs', {
      method: 'POST',
      body: JSON.stringify({ node_ids: nodeIds }),
    }),
  getProbeSettings: () => request<ProbeSettings>('/api/probe/settings'),
  updateProbeSettings: (payload: {
    gemini_embed_enabled?: boolean
    gemini_api_key?: string
    clear_gemini_api_key?: boolean
    schedule_enabled?: boolean
    schedule_time?: string
  }) =>
    request<ProbeSettings>('/api/probe/settings', {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),

  // Jobs & Events
  listJobs: () => request<{ items: Job[] }>('/api/jobs'),
  getJob: (id: string) => request<{ job: Job }>(`/api/jobs/${encodeURIComponent(id)}`),
  listEvents: () => request<{ items: AuditEvent[] }>('/api/events'),

  // Live Feeds Preview & Global Token
  previewFeed: (format: ClientFormat, scope: FeedScope, allowEmptyCapability = true) =>
    request<PreviewResponse>('/api/feeds/preview', {
      method: 'POST',
      body: JSON.stringify({
        format,
        scope,
        allow_empty_capability: allowEmptyCapability,
      }),
    }),
  getGlobalToken: () => request<{ token: string }>('/api/tokens/global'),
  rotateGlobalToken: () => request<{ token: string }>('/api/tokens/global/rotate', { method: 'POST' }),

  // Mihomo Per-Node Relay Gateway
  getMihomoUpdate: () => request<{ current_version: string; latest_version: string; auto_update: boolean; last_checked: string | null; last_error: string; updating: boolean; relay_restart_required: boolean; channel: string; has_github_token: boolean; proxy_node_id: string; phase: string; downloaded_bytes: number; total_bytes: number }>('/api/mihomo/update'),
  setMihomoProxyNode: (proxy_node_id: string) => request('/api/mihomo/update', { method: 'PUT', body: JSON.stringify({ proxy_node_id }) }),
  setMihomoGitHubToken: (github_token: string) => request('/api/mihomo/update', { method: 'PUT', body: JSON.stringify({ github_token }) }),
  setMihomoChannel: (channel: string) => request('/api/mihomo/update', { method: 'PUT', body: JSON.stringify({ channel }) }),
  setMihomoAutoUpdate: (auto_update: boolean) => request<{ auto_update: boolean }>('/api/mihomo/update', { method: 'PUT', body: JSON.stringify({ auto_update }) }),
  updateMihomo: () => request<{ current_version: string; latest_version: string; auto_update: boolean; last_checked: string | null; last_error: string; updating: boolean; relay_restart_required: boolean; channel: string; has_github_token: boolean; proxy_node_id: string; phase: string; downloaded_bytes: number; total_bytes: number }>('/api/mihomo/update', { method: 'POST' }),
  getRelayStatus: () => request<RelayStatus>('/api/relay/status'),
  updateRelayConfig: (payload: {
    listen_host?: string
    advertise_host?: string
    port_start?: number
    port_end?: number
    listener_type?: 'mixed' | 'socks'
    auto_reload?: boolean
    source_ids?: number[]
    auth_enabled?: boolean
    auth_username?: string
    auth_password?: string
    reallocate?: boolean
  }) =>
    request<RelayStatus>('/api/relay/config', {
      method: 'PATCH',
      body: JSON.stringify(payload),
    }),
  startRelay: () => request<RelayStatus>('/api/relay/start', { method: 'POST' }),
  stopRelay: () => request<RelayStatus>('/api/relay/stop', { method: 'POST' }),
  reloadRelay: () => request<RelayStatus>('/api/relay/reload', { method: 'POST' }),
  toggleRelayBinding: (nodeId: string, enabled: boolean) =>
    request<RelayStatus>(`/api/relay/bindings/${encodeURIComponent(nodeId)}/toggle`, {
      method: 'POST',
      body: JSON.stringify({ enabled }),
    }),
}

// Poll a background job until terminal state
export async function waitForJob(
  jobId: string,
  onProgress?: (job: Job) => void,
  intervalMs = 700,
): Promise<Job> {
  for (;;) {
    const { job } = await api.getJob(jobId)
    onProgress?.(job)
    if (job.status === 'success' || job.status === 'failed') {
      return job
    }
    await new Promise((r) => setTimeout(r, intervalMs))
  }
}

export function formatBytes(bytes: number | null | undefined): string {
  if (bytes === null || bytes === undefined) return '未知'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let v = bytes
  let idx = 0
  while (v >= 1024 && idx < units.length - 1) {
    v /= 1024
    idx++
  }
  return `${v.toFixed(v >= 100 ? 0 : 1)} ${units[idx]}`
}

export function formatDateTime(iso: string | null | undefined): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '—'
  return new Intl.DateTimeFormat('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  }).format(d)
}

export function daysUntil(iso: string | null | undefined): number | null {
  if (!iso) return null
  const ms = new Date(iso).getTime() - Date.now()
  return Math.ceil(ms / (24 * 3600 * 1000))
}
