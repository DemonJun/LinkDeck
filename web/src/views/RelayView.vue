<script setup lang="ts">
import { computed, onMounted, onUnmounted, reactive, ref, watch } from 'vue'
import { message } from 'ant-design-vue'
import {
  PlayCircleOutlined,
  PauseCircleOutlined,
  ReloadOutlined,
  SettingOutlined,
  CopyOutlined,
} from '@ant-design/icons-vue'
import { api, formatBytes, formatDateTime } from '@/api/client'
import StatusChip from '@/components/StatusChip.vue'
import type { RelayBindingView, RelayStatus, Source } from '@/types'

function displayKernelVersion(version: string): string {
  if (!version) return '未知'
  return version.split(/\s*Use tags\s*:/i, 1)[0].replace(/\s+(?:darwin|linux|windows|freebsd|android)\s+.*/i, '').trim()
}

const githubToken = ref('')
const tokenBusy = ref(false)
async function saveGitHubToken(clear = false) {
  if (!clear && !githubToken.value.trim()) { message.warning('请输入 GitHub Token'); return }
  tokenBusy.value = true
  try {
    await api.setMihomoGitHubToken(clear ? '' : githubToken.value.trim())
    githubToken.value = ''
    kernelInfo.value = await api.getMihomoUpdate()
    message.success(clear ? 'GitHub Token 已清除' : 'GitHub Token 已保存')
  } catch (err: any) { message.error(err?.message || '保存 GitHub Token 失败') }
  finally { tokenBusy.value = false }
}

const kernelBusy = ref(false)
const kernelUpdating = ref(false)
const kernelLoading = ref(false)
const kernelLoadError = ref('')
const kernelInfo = ref<Awaited<ReturnType<typeof api.getMihomoUpdate>> | null>(null)
async function loadKernelSettings() {
  kernelLoading.value = true
  kernelLoadError.value = ''
  try { kernelInfo.value = await api.getMihomoUpdate() }
  catch (err: any) { kernelLoadError.value = err?.message || '读取内核更新设置失败' }
  finally { kernelLoading.value = false }
}
async function setKernelProxy(nodeID: string) {
  kernelBusy.value = true
  try { await api.setMihomoProxyNode(nodeID); kernelInfo.value = await api.getMihomoUpdate() }
  catch (err: any) { message.error(err?.message || '保存更新代理失败') }
  finally { kernelBusy.value = false }
}
async function setKernelChannel(channel: string) {
  kernelBusy.value = true
  try { await api.setMihomoChannel(channel); kernelInfo.value = await api.getMihomoUpdate() }
  catch (err: any) { message.error(err?.message || '保存内核渠道失败') }
  finally { kernelBusy.value = false }
}
async function setKernelAuto(enabled: boolean) {
  kernelBusy.value = true
  try { await api.setMihomoAutoUpdate(enabled); kernelInfo.value = await api.getMihomoUpdate() }
  catch (err: any) { message.error(err?.message || '保存自动更新设置失败') }
  finally { kernelBusy.value = false }
}
async function updateKernel() {
  kernelBusy.value = true
  kernelUpdating.value = true
  try { kernelInfo.value = await api.updateMihomo(); message.success('内核更新完成'); await loadAll(true) }
  catch (err: any) { message.error(err?.message || '内核更新失败'); try { kernelInfo.value = await api.getMihomoUpdate() } catch {} }
  finally { kernelBusy.value = false; kernelUpdating.value = false }
}

const loading = ref(false)
const actionLoading = ref(false)
const togglingNodeId = ref<string | null>(null)
const status = ref<RelayStatus | null>(null)
const sources = ref<Source[]>([])

// Filters for port bindings table
const filters = reactive({
  q: '',
  source_id: 'all',
  cap: 'all' as 'all' | 'gpt' | 'gem' | 'ai' | 'active' | 'paused',
})

// Settings modal
const settingsOpen = ref(false)
let kernelPollTimer: number | undefined
let kernelPollBusy = false
watch(settingsOpen, (open) => {
  if (kernelPollTimer) window.clearInterval(kernelPollTimer)
  kernelPollTimer = undefined
  if (!open) return
  kernelPollTimer = window.setInterval(async () => {
    if (kernelPollBusy) return
    kernelPollBusy = true
    try { kernelInfo.value = await api.getMihomoUpdate() } catch { /* next poll retries */ }
    finally { kernelPollBusy = false }
  }, 1000)
})
const savingConfig = ref(false)
const settingsForm = reactive({
  listen_host: '0.0.0.0',
  advertise_host: '',
  port_start: 20000,
  port_end: 20999,
  listener_type: 'mixed' as 'mixed' | 'socks',
  auto_reload: true,
  source_ids: [] as number[],
  auth_enabled: false,
  auth_username: '',
  auth_password: '',
  reallocate: false,
})

const filteredBindings = computed(() => {
  const list = status.value?.bindings || []
  const q = filters.q.trim().toLowerCase()
  return list.filter((b) => {
    if (filters.source_id !== 'all' && !b.source_ids.includes(Number(filters.source_id))) {
      return false
    }
    if (filters.cap === 'gpt' && b.gpt_status !== 'pass') return false
    if (filters.cap === 'gem' && b.gem_status !== 'pass') return false
    if (filters.cap === 'ai' && (b.gpt_status !== 'pass' || b.gem_status !== 'pass')) return false
    if (filters.cap === 'active' && !b.active) return false
    if (filters.cap === 'paused' && b.enabled) return false
    if (q) {
      const hay = `${b.port} ${b.name} ${b.original_name} ${b.region} ${b.protocol} ${b.source_names.join(' ')}`.toLowerCase()
      if (!hay.includes(q)) return false
    }
    return true
  })
})

function copyFilteredList(kind: 'socks5' | 'http') {
  const list = filteredBindings.value.filter((b) => b.enabled)
  if (!list.length) {
    message.warning('当前筛选结果中没有已启用的端口节点')
    return
  }
  const lines = list.map((b) => {
    const addr = kind === 'http' ? b.http_proxy_addr : b.proxy_addr
    return `${addr}#${encodeURIComponent(b.name)}`
  })
  void copyText(lines.join('\n'), ` ${list.length} 条 ${kind.toUpperCase()} 节点`)
}

function compareLatency(a: RelayBindingView, b: RelayBindingView, sortOrder?: 'ascend' | 'descend' | null): number {
  const va = a.latency_ms
  const vb = b.latency_ms
  if (va === null && vb === null) return 0
  if (va === null) return sortOrder === 'descend' ? -1 : 1
  if (vb === null) return sortOrder === 'descend' ? 1 : -1
  return va - vb
}

function compareDownload(a: RelayBindingView, b: RelayBindingView, sortOrder?: 'ascend' | 'descend' | null): number {
  const va = a.speed_result?.status === 'pass' ? a.speed_result.speed_mbps : null
  const vb = b.speed_result?.status === 'pass' ? b.speed_result.speed_mbps : null
  if (va === null && vb === null) return 0
  if (va === null) return sortOrder === 'descend' ? -1 : 1
  if (vb === null) return sortOrder === 'descend' ? 1 : -1
  return va - vb
}

const columns = [
  {
    title: '端口',
    key: 'port',
    width: 110,
    sorter: (a: RelayBindingView, b: RelayBindingView) => a.port - b.port,
    sortDirections: ['ascend', 'descend'] as ('ascend' | 'descend')[],
  },
  { title: '节点', key: 'node', width: 250 },
  {
    title: '延迟',
    key: 'latency',
    width: 95,
    sorter: compareLatency,
    sortDirections: ['ascend', 'descend'] as ('ascend' | 'descend')[],
  },
  {
    title: '下载速率',
    key: 'download',
    width: 165,
    sorter: compareDownload,
    sortDirections: ['descend', 'ascend'] as ('ascend' | 'descend')[],
  },
  { title: '能力', key: 'caps', width: 175 },
  { title: '代理入口', key: 'proxy', width: 260 },
  { title: '启用', key: 'enabled', width: 78, align: 'right' as const },
]

async function loadAll(silent = false) {
  if (!silent) loading.value = true
  try {
    const [st, srcRes] = await Promise.all([
      api.getRelayStatus(),
      api.listSources(),
    ])
    status.value = st
    sources.value = srcRes.items
  } catch (err: any) {
    if (!silent) message.error(err?.message || '加载节点中继状态失败')
  } finally {
    if (!silent) loading.value = false
  }
}

async function handleStart() {
  actionLoading.value = true
  try {
    status.value = await api.startRelay()
    message.success(`节点中继已启动，暴露 ${status.value.active_ports} 个端口`)
  } catch (err: any) {
    message.error(err?.message || '启动失败')
    await loadAll(true)
  } finally {
    actionLoading.value = false
  }
}

async function handleStop() {
  actionLoading.value = true
  try {
    status.value = await api.stopRelay()
    message.info('节点中继已停止')
  } catch (err: any) {
    message.error(err?.message || '停止失败')
  } finally {
    actionLoading.value = false
  }
}

async function handleReload() {
  actionLoading.value = true
  try {
    status.value = await api.reloadRelay()
    message.success(`已热重载，当前暴露 ${status.value.active_ports} 个端口`)
  } catch (err: any) {
    message.error(err?.message || '热重载失败')
    await loadAll(true)
  } finally {
    actionLoading.value = false
  }
}

async function handleToggleNode(record: RelayBindingView, next: boolean) {
  togglingNodeId.value = record.node_id
  try {
    status.value = await api.toggleRelayBinding(record.node_id, next)
    message.success(next ? `已启用端口 ${record.port}` : `已停用端口 ${record.port}`)
  } catch (err: any) {
    message.error(err?.message || '切换节点端口失败')
  } finally {
    togglingNodeId.value = null
  }
}

function openSettings() {
  void loadKernelSettings()
  const cfg = status.value?.config
  if (cfg) {
    settingsForm.listen_host = cfg.listen_host || '0.0.0.0'
    settingsForm.advertise_host = cfg.advertise_host || ''
    settingsForm.port_start = cfg.port_start || 20000
    settingsForm.port_end = cfg.port_end || 20999
    settingsForm.listener_type = cfg.listener_type || 'mixed'
    settingsForm.auto_reload = cfg.auto_reload
    settingsForm.source_ids = [...(cfg.source_ids || [])]
    settingsForm.auth_enabled = cfg.auth_enabled
    settingsForm.auth_username = cfg.auth_username || ''
    settingsForm.auth_password = cfg.auth_password || ''
    settingsForm.reallocate = false
  }
  settingsOpen.value = true
}

async function saveSettings() {
  savingConfig.value = true
  try {
    status.value = await api.updateRelayConfig({
      listen_host: settingsForm.listen_host.trim() || '0.0.0.0',
      advertise_host: settingsForm.advertise_host.trim(),
      port_start: settingsForm.port_start,
      port_end: settingsForm.port_end,
      listener_type: settingsForm.listener_type,
      auto_reload: settingsForm.auto_reload,
      source_ids: settingsForm.source_ids,
      auth_enabled: settingsForm.auth_enabled,
      auth_username: settingsForm.auth_username.trim(),
      auth_password: settingsForm.auth_password.trim(),
      reallocate: settingsForm.reallocate,
    })
    settingsOpen.value = false
    message.success(status.value.running ? '中继配置已保存并热重载' : '中继配置已保存')
  } catch (err: any) {
    message.error(err?.message || '保存中继配置失败')
  } finally {
    savingConfig.value = false
  }
}

async function copyText(text: string, label = '内容') {
  try {
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(text)
      message.success(`已复制${label}`)
      return
    }
    const ta = document.createElement('textarea')
    ta.value = text
    ta.style.position = 'fixed'
    ta.style.top = '-9999px'
    ta.style.left = '-9999px'
    ta.setAttribute('readonly', '')
    document.body.appendChild(ta)
    ta.select()
    ta.setSelectionRange(0, text.length)
    const ok = document.execCommand('copy')
    document.body.removeChild(ta)
    if (ok) {
      message.success(`已复制${label}`)
    } else {
      message.warning('复制失败，请手动选中复制')
    }
  } catch {
    message.warning('复制失败，请手动选中复制')
  }
}

interface Connection {
  id: string
  metadata: { network?: string; host?: string; destinationIP?: string; destinationPort?: string; sourceIP?: string; inboundPort?: string }
  chains?: string[]
  upload: number
  download: number
  start: string
}
const dashboard = ref<{ uploadTotal: number; downloadTotal: number; connections: Connection[] } | null>(null)
const dashboardError = ref('')
let dashboardTimer: number | undefined
let dashboardBusy = false
async function loadDashboard() {
  if (dashboardBusy) return
  if (!status.value?.running) { dashboard.value = null; dashboardError.value = ''; return }
  dashboardBusy = true
  try {
    const response = await fetch('/api/relay/connections', { credentials: 'same-origin', cache: 'no-store' })
    if (!response.ok) throw new Error('无法读取 Mihomo 连接信息')
    const data = await response.json()
    dashboard.value = { uploadTotal: data.uploadTotal || 0, downloadTotal: data.downloadTotal || 0, connections: data.connections || [] }
    dashboardError.value = ''
  } catch { dashboardError.value = '无法读取 Mihomo 连接信息'; dashboard.value = null }
  finally { dashboardBusy = false }
}
onMounted(async () => {
  await loadAll()
  await loadDashboard()
  dashboardTimer = window.setInterval(() => { void loadDashboard() }, 3000)
})
onUnmounted(() => {
  if (dashboardTimer) window.clearInterval(dashboardTimer)
  if (kernelPollTimer) window.clearInterval(kernelPollTimer)
})
</script>

<template>
  <header class="ld-pagehead">
    <div style="display: flex; align-items: center; gap: 12px; flex-wrap: wrap">
      <h1 style="margin: 0">节点中继</h1>
      <span v-if="status?.running" class="ld-chip green">运行中 · PID {{ status.pid }}</span>
      <span v-else class="ld-chip">已停止</span>
      <span v-if="status?.config.auto_reload" class="ld-chip blue">自动热载</span>
    </div>

    <a-space wrap>
      <a-button @click="loadAll()" :loading="loading">
        <template #icon><ReloadOutlined /></template>
        刷新
      </a-button>
      <a-button @click="openSettings">
        <template #icon><SettingOutlined /></template>
        中继设置
      </a-button>
      <template v-if="status?.running">
        <a-button :loading="actionLoading" @click="handleReload">
          <template #icon><ReloadOutlined /></template>
          立即热载
        </a-button>
        <a-button danger :loading="actionLoading" @click="handleStop">
          <template #icon><PauseCircleOutlined /></template>
          停止中继
        </a-button>
      </template>
      <a-button
        v-else
        type="primary"
        :loading="actionLoading"
        :disabled="status !== null && !status.mihomo_available"
        @click="handleStart"
      >
        <template #icon><PlayCircleOutlined /></template>
        启动中继
      </a-button>
    </a-space>
  </header>

  <section class="ld-panel" style="margin-bottom: 14px">
    <div class="ld-ph"><h2>Mihomo Dashboard</h2><span class="ld-chip">每 3 秒更新</span></div>
    <div v-if="!status?.running" class="ld-pbody">中继启动后显示连接信息</div>
    <div v-else-if="dashboardError" class="ld-pbody">{{ dashboardError }}</div>
    <template v-else-if="dashboard">
      <div class="ld-pbody" style="display:flex; gap:32px; flex-wrap:wrap">
        <span>活跃连接 <strong>{{ dashboard.connections.length }}</strong></span>
        <span>累计上传 <strong>{{ formatBytes(dashboard.uploadTotal) }}</strong></span>
        <span>累计下载 <strong>{{ formatBytes(dashboard.downloadTotal) }}</strong></span>
      </div>
      <a-table :data-source="dashboard.connections" :columns="[
        { title: '目标', key: 'destination' }, { title: '来源', key: 'source' },
        { title: '代理链', key: 'chain' }, { title: '上传 / 下载', key: 'traffic' },
        { title: '开始时间', key: 'start' },
      ]" row-key="id" size="small" :pagination="{ pageSize: 10, showTotal: (t: number) => `共 ${t} 条` }" :scroll="{ x: 700 }">
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'destination'">{{ record.metadata.host || record.metadata.destinationIP || '—' }}:{{ record.metadata.destinationPort }}</template>
          <template v-else-if="column.key === 'source'">{{ record.metadata.sourceIP || '—' }} <span class="ld-tiny">{{ record.metadata.network }}</span></template>
          <template v-else-if="column.key === 'chain'">{{ (record.chains || []).join(' → ') || '—' }}</template>
          <template v-else-if="column.key === 'traffic'">{{ formatBytes(record.upload) }} / {{ formatBytes(record.download) }}</template>
          <template v-else-if="column.key === 'start'">{{ formatDateTime(record.start) }}</template>
        </template>
      </a-table>
    </template>
  </section>

  <div v-if="status?.last_error" class="ld-callout warn" style="margin-bottom: 14px">
    {{ status.last_error }}
  </div>

  <!-- 4 Compact KPI Cards -->
  <div v-if="status" class="ld-kpi-grid" style="margin-bottom: 14px">
    <div class="ld-kpi-card" style="cursor: default">
      <div class="ld-kpi-label"><span>暴露端口</span></div>
      <div class="ld-kpi-num">{{ status.active_ports }} / {{ status.total_bindings }}</div>
      <div class="ld-tiny">协议 {{ status.config.listener_type }} · 监听 {{ status.config.listen_host }}</div>
    </div>
    <div class="ld-kpi-card" style="cursor: default">
      <div class="ld-kpi-label"><span>AI 隔离端口</span></div>
      <div class="ld-kpi-num" style="font-size: 17px">
        ChatGPT {{ status.gpt_active_ports }} · Gemini {{ status.gem_active_ports }}
      </div>
      <div class="ld-tiny">随测活结果自动同步</div>
    </div>
    <div class="ld-kpi-card" style="cursor: default">
      <div class="ld-kpi-label"><span>端口段</span></div>
      <div class="ld-kpi-num" style="font-size: 20px">
        {{ status.config.port_start }} - {{ status.config.port_end }}
      </div>
      <div class="ld-tiny">节点端口持久化固定映射</div>
    </div>
    <div class="ld-kpi-card" style="cursor: default">
      <div class="ld-kpi-label"><span>对外地址</span></div>
      <div class="ld-kpi-num" style="font-size: 20px">{{ status.effective_host }}</div>
      <div class="ld-tiny">
        {{ status.last_reload_at ? `上次热载 ${formatDateTime(status.last_reload_at)}` : '尚未启动' }}
      </div>
    </div>
  </div>

  <!-- Port Bindings Table -->
  <div style="display: flex; flex-wrap: wrap; gap: 10px; margin-bottom: 12px">
    <a-input
      v-model:value="filters.q"
      placeholder="搜索端口、节点名、原名、地区、协议…"
      allow-clear
      style="width: 260px"
    />
    <a-select v-model:value="filters.source_id" style="width: 165px">
      <a-select-option value="all">全部来源</a-select-option>
      <a-select-option v-for="s in sources" :key="s.id" :value="String(s.id)">
        {{ s.name }}
      </a-select-option>
    </a-select>
    <a-select v-model:value="filters.cap" style="width: 195px">
      <a-select-option value="all">全部端口</a-select-option>
      <a-select-option value="active">监听中</a-select-option>
      <a-select-option value="gpt">ChatGPT 可用</a-select-option>
      <a-select-option value="gem">Gemini 可用</a-select-option>
      <a-select-option value="ai">双解锁 (ChatGPT + Gemini)</a-select-option>
      <a-select-option value="paused">已关闭</a-select-option>
    </a-select>
  </div>

  <section class="ld-panel">
    <div class="ld-ph">
      <h2>独立端口映射</h2>
      <a-space :size="8" wrap>
        <a-button size="small" :disabled="!filteredBindings.length" @click="copyFilteredList('socks5')">
          <template #icon><CopyOutlined /></template>
          复制 SOCKS5 列表
        </a-button>
        <a-button
          v-if="status?.config.listener_type === 'mixed'"
          size="small"
          :disabled="!filteredBindings.length"
          @click="copyFilteredList('http')"
        >
          <template #icon><CopyOutlined /></template>
          复制 HTTP 列表
        </a-button>
        <span class="ld-chip">{{ filteredBindings.length }} 条</span>
      </a-space>
    </div>

    <a-table
      :loading="loading"
      :columns="columns"
      :data-source="filteredBindings"
      :pagination="{ pageSize: 20, showSizeChanger: true, pageSizeOptions: ['20', '50', '100'], showTotal: (t: number) => `共 ${t} 条` }"
      row-key="node_id"
      :scroll="{ x: 1040 }"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'port'">
          <a-tag :color="record.active ? 'green' : 'default'" style="font-variant-numeric: tabular-nums; font-weight: 700">
            :{{ record.port }}
          </a-tag>
        </template>

        <template v-else-if="column.key === 'node'">
          <strong>{{ record.name }}</strong>
          <div v-if="record.original_name && record.original_name !== record.name" class="ld-tiny">
            原名：{{ record.original_name }}
          </div>
          <div class="ld-tiny">
            {{ record.source_names.join(' / ') }} · {{ record.region }} · {{ record.protocol }}
          </div>
        </template>

        <template v-else-if="column.key === 'latency'">
          <span style="font-variant-numeric: tabular-nums; font-weight: 600">
            {{ record.latency_ms !== null ? `${record.latency_ms} ms` : '—' }}
          </span>
        </template>

        <template v-else-if="column.key === 'download'">
          <template v-if="record.speed_result && record.speed_result.status === 'pass'">
            <strong style="font-variant-numeric: tabular-nums; color: #097154">
              {{ record.speed_result.speed_mbps.toFixed(1) }} MB/s
            </strong>
            <span class="ld-tiny" style="margin-left: 4px; font-variant-numeric: tabular-nums">
              ({{ Math.round(record.speed_result.speed_megabits) }} Mbps)
            </span>
          </template>
          <span v-else class="ld-tiny">—</span>
        </template>

        <template v-else-if="column.key === 'caps'">
          <a-space :size="4" wrap>
            <a-tag v-if="record.gpt_status === 'pass'" color="blue">ChatGPT</a-tag>
            <a-tag v-if="record.gem_status === 'pass'" color="cyan">Gemini</a-tag>
            <StatusChip v-if="record.gpt_status !== 'pass' && record.gem_status !== 'pass'" :status="record.base_status" />
          </a-space>
        </template>

        <template v-else-if="column.key === 'proxy'">
          <div style="display: flex; align-items: center; gap: 6px">
            <code style="font-size: 12px">{{ record.proxy_addr }}</code>
            <a-button type="link" size="small" style="padding: 0 4px" @click="copyText(record.proxy_addr, 'SOCKS5 地址')">
              SOCKS5
            </a-button>
            <a-button
              v-if="status?.config.listener_type === 'mixed'"
              type="link"
              size="small"
              style="padding: 0 4px"
              @click="copyText(record.http_proxy_addr, 'HTTP 地址')"
            >
              HTTP
            </a-button>
          </div>
        </template>

        <template v-else-if="column.key === 'enabled'">
          <a-switch
            size="small"
            :checked="record.enabled"
            :loading="togglingNodeId === record.node_id"
            @change="(val: any) => handleToggleNode(record, Boolean(val))"
          />
        </template>
      </template>
    </a-table>
  </section>

  <!-- Relay Settings Modal -->
  <a-modal
    v-model:open="settingsOpen"
    title="节点中继设置"
    ok-text="保存并生效"
    cancel-text="取消"
    :confirm-loading="savingConfig"
    :width="920"
    @ok="saveSettings"
  >
    <a-form layout="vertical" style="margin-top: 12px">
      <div class="relay-settings-grid">
      <div class="relay-settings-options">
      <a-row :gutter="12">
        <a-col :span="12">
          <a-form-item label="监听地址">
            <a-input v-model:value="settingsForm.listen_host" placeholder="0.0.0.0" />
          </a-form-item>
        </a-col>
        <a-col :span="12">
          <a-form-item label="对外宣告地址（留空自动识别）">
            <a-input v-model:value="settingsForm.advertise_host" placeholder="例如：10.10.10.2" allow-clear />
          </a-form-item>
        </a-col>
      </a-row>

      <a-row :gutter="12">
        <a-col :span="8">
          <a-form-item label="起始端口">
            <a-input-number v-model:value="settingsForm.port_start" :min="1024" :max="65000" style="width: 100%" />
          </a-form-item>
        </a-col>
        <a-col :span="8">
          <a-form-item label="结束端口">
            <a-input-number v-model:value="settingsForm.port_end" :min="1024" :max="65535" style="width: 100%" />
          </a-form-item>
        </a-col>
        <a-col :span="8">
          <a-form-item label="端口协议">
            <a-select v-model:value="settingsForm.listener_type">
              <a-select-option value="mixed">mixed (HTTP+SOCKS5)</a-select-option>
              <a-select-option value="socks">socks5</a-select-option>
            </a-select>
          </a-form-item>
        </a-col>
      </a-row>

      <a-form-item label="暴露订阅来源（留空代表全部存活节点）">
        <a-select
          v-model:value="settingsForm.source_ids"
          mode="multiple"
          placeholder="默认暴露全部订阅的存活节点"
          allow-clear
        >
          <a-select-option v-for="s in sources" :key="s.id" :value="s.id">
            {{ s.name }}
          </a-select-option>
        </a-select>
      </a-form-item>

      <a-space direction="vertical" :size="8" style="width: 100%">
        <a-checkbox v-model:checked="settingsForm.auto_reload">节点同步 / 探测 / 撤销变更后自动热重载</a-checkbox>
        <a-checkbox v-model:checked="settingsForm.auth_enabled">启用代理认证（局域网可不开启）</a-checkbox>
        <a-row v-if="settingsForm.auth_enabled" :gutter="12" style="margin-top: 6px">
          <a-col :span="12">
            <a-input v-model:value="settingsForm.auth_username" placeholder="用户名" />
          </a-col>
          <a-col :span="12">
            <a-input-password v-model:value="settingsForm.auth_password" placeholder="密码" />
          </a-col>
        </a-row>
        <a-checkbox v-model:checked="settingsForm.reallocate">保存时重新按序分配所有端口</a-checkbox>
      </a-space>
      </div>

      <section class="kernel-panel" aria-label="Mihomo 内核设置">
        <div class="kernel-heading">
          <strong>Mihomo 内核</strong>
          <a-button size="small" :loading="kernelBusy || !!kernelInfo?.updating" :disabled="!kernelInfo || tokenBusy" @click="updateKernel">检查并更新</a-button>
        </div>
        <a-spin :spinning="kernelLoading">
          <template v-if="kernelInfo">
            <div v-if="kernelInfo.updating || kernelUpdating" class="kernel-progress" aria-live="polite">
              <div class="kernel-progress-heading">
                <span>{{ ({ checking: '检查版本', downloading: '下载内核', verifying: '校验内核', installing: '安装内核' } as Record<string, string>)[kernelInfo.phase] || '正在更新' }}</span>
                <span v-if="kernelInfo.phase === 'downloading'">{{ formatBytes(kernelInfo.downloaded_bytes) }}<template v-if="kernelInfo.total_bytes > 0"> / {{ formatBytes(kernelInfo.total_bytes) }}</template></span>
              </div>
              <a-progress v-if="kernelInfo.phase === 'downloading' && kernelInfo.total_bytes > 0" :percent="Math.min(100, Math.round(kernelInfo.downloaded_bytes / kernelInfo.total_bytes * 100))" size="small" status="active" />
              <a-progress v-else :percent="100" :show-info="false" size="small" status="active" />
            </div>
            <div class="kernel-channel">
              <span>更新渠道</span>
              <a-select aria-label="内核更新渠道" :value="kernelInfo.channel" :disabled="kernelBusy || kernelInfo.updating" style="width: 190px" @change="(v: any) => setKernelChannel(String(v))">
                <a-select-option value="release">Release</a-select-option>
                <a-select-option value="preview">Preview</a-select-option>
                <a-select-option value="smart">Smart</a-select-option>
              </a-select>
            </div>
            <div class="kernel-channel">
              <span>下载代理</span>
              <a-select aria-label="内核下载代理" :value="kernelInfo.proxy_node_id || ''" :disabled="kernelBusy || kernelInfo.updating" style="width: 190px" @change="(v: any) => setKernelProxy(String(v))">
                <a-select-option value="">系统默认网络</a-select-option>
                <a-select-option v-if="kernelInfo.proxy_node_id && !status?.bindings.some(b => b.node_id === kernelInfo?.proxy_node_id && b.active)" :value="kernelInfo.proxy_node_id">已选节点（未运行）</a-select-option>
                <a-select-option v-for="binding in (status?.bindings || []).filter(b => b.active)" :key="binding.node_id" :value="binding.node_id">{{ binding.name }} · {{ binding.port }}</a-select-option>
              </a-select>
            </div>
            <div class="kernel-token">
              <label for="github-update-token">GitHub Token <span class="kernel-caption">{{ kernelInfo.has_github_token ? '已配置' : '未配置' }}</span></label>
              <div class="kernel-token-actions">
                <a-input-password id="github-update-token" v-model:value="githubToken" placeholder="输入 Token" autocomplete="new-password" />
                <a-button :loading="tokenBusy" :disabled="kernelBusy || kernelInfo.updating" @click="saveGitHubToken()">保存</a-button>
                <a-button v-if="kernelInfo.has_github_token" :disabled="kernelBusy || tokenBusy || kernelInfo.updating" @click="saveGitHubToken(true)">清除</a-button>
              </div>
            </div>
            <div class="kernel-details">
              <div class="kernel-detail"><span>当前版本</span><strong>{{ displayKernelVersion(kernelInfo.current_version) }}</strong></div>
              <div class="kernel-detail"><span>最新版本</span><strong>{{ kernelInfo.latest_version || '尚未检查' }}</strong></div>
              <div class="kernel-detail"><span>上次检查</span><strong>{{ formatDateTime(kernelInfo.last_checked) }}</strong></div>
            </div>
            <div class="kernel-auto">
              <div><strong>自动更新</strong><div class="kernel-caption">每天检查一次</div></div>
              <a-switch aria-label="自动更新" :checked="kernelInfo.auto_update" :loading="kernelBusy" @change="(v: any) => setKernelAuto(Boolean(v))" />
            </div>
            <div v-if="kernelInfo.relay_restart_required" class="kernel-notice">内核已更新，重启中继后生效。</div>
          </template>
          <div v-else-if="kernelLoadError" class="kernel-error">{{ kernelLoadError }} <a-button type="link" size="small" @click="loadKernelSettings">重试</a-button></div>
          <div v-else class="kernel-caption">正在读取内核状态…</div>
        </a-spin>
      </section>
      </div>
    </a-form>
  </a-modal>
</template>


<style scoped>
.relay-settings-grid { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 28px; align-items: start; }
.relay-settings-options { min-width: 0; }
.kernel-progress { margin: 0 0 16px; }
.kernel-progress-heading { display: flex; justify-content: space-between; gap: 12px; color: #52637b; font-size: 12px; }
.kernel-panel { min-width: 0; padding-left: 24px; border-left: 1px solid #e8e8e8; }
@media (max-width: 700px) { .relay-settings-grid { grid-template-columns: 1fr; gap: 20px; } .kernel-panel { padding: 18px 0 0; border-left: 0; border-top: 1px solid #e8e8e8; } }
.kernel-heading, .kernel-auto { display: flex; align-items: center; justify-content: space-between; gap: 16px; }
.kernel-heading { margin-bottom: 16px; }
.kernel-heading > strong { color: #262626; font-size: 14px; font-weight: 600; }
.kernel-caption, .kernel-detail > span { color: #8c8c8c; font-size: 12px; }
.kernel-token { margin-bottom: 16px; }
.kernel-token label { display: block; margin-bottom: 6px; font-size: 12px; color: #687a93; }
.kernel-token-actions { display: flex; gap: 8px; }
.kernel-token-actions :deep(.ant-input-affix-wrapper) { flex: 1; min-width: 0; }
.kernel-channel { display: flex; align-items: center; justify-content: space-between; gap: 12px; margin-bottom: 14px; }
.kernel-channel > span { color: #687a93; font-size: 12px; }
.kernel-details { display: grid; gap: 10px; }
.kernel-detail { display: grid; grid-template-columns: 64px minmax(0, 1fr); align-items: baseline; gap: 12px; line-height: 1.5; }
.kernel-detail strong { min-width: 0; color: #434343; font-size: 13px; font-weight: 400; overflow-wrap: anywhere; }
.kernel-auto { margin-top: 18px; padding-top: 14px; border-top: 1px solid #f0f0f0; }
.kernel-auto strong { color: #262626; font-size: 13px; font-weight: 500; }
.kernel-auto .kernel-caption { margin-top: 2px; }
.kernel-notice, .kernel-error { margin-top: 12px; padding: 8px 10px; border-radius: 6px; font-size: 12px; overflow-wrap: anywhere; }
.kernel-notice { color: #665217; background: #fff6d9; }
.kernel-error { color: #a32938; background: #fff0f1; }
</style>
