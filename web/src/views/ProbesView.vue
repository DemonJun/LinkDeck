<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { message, Modal } from 'ant-design-vue'
import { ThunderboltOutlined, DashboardOutlined, SettingOutlined } from '@ant-design/icons-vue'
import { api, formatDateTime, waitForJob } from '@/api/client'
import StatusChip from '@/components/StatusChip.vue'
import type { Job, NodeItem, ProbeResult, ProbeResultView, ProbeSettings, Source } from '@/types'

const route = useRoute()
const router = useRouter()

const activeTab = ref<'probe' | 'speed'>(route.query.tab === 'speed' ? 'speed' : 'probe')

const loading = ref(false)
const nodes = ref<NodeItem[]>([])
const sources = ref<Source[]>([])
const runnerMeta = ref({
  runner_id: 'Local-Runner-01',
  address_family: 'ipv4',
  rule_version: 'trace-v2',
  runner_mode: 'mihomo',
})

// Probe state
const probingAll = ref(false)
const probingNodeIds = ref<Set<string>>(new Set())
const activeProbeJob = ref<Job | null>(null)

// Dedicated Speed Test state
const speedLoading = ref(false)
const speedNodes = ref<NodeItem[]>([])
const speedRunning = ref(false)
const speedNodeIds = ref<Set<string>>(new Set())
const activeSpeedJob = ref<Job | null>(null)
const selectedSpeedKeys = ref<string[]>([])

const filters = reactive({
  q: '',
  source_id: (route.query.source_id as string) || 'all',
  target: (route.query.target as string) || 'base',
  work: (route.query.work as string) || 'all',
  order: 'name',
})

const speedFilters = reactive({
  q: '',
  source_id: 'all',
  state: 'all' as 'all' | 'untested' | 'pass' | 'fail',
})

// Evidence drawer
const evidenceOpen = ref(false)
const evidenceLoading = ref(false)
const selectedNode = ref<NodeItem | null>(null)
const nodeHistory = ref<ProbeResult[]>([])

// Probe settings modal (daily schedule + Gemini Embedding verification)
const probeSettings = ref<ProbeSettings>({
  gemini_embed_enabled: false,
  gemini_embed_model: 'gemini-embedding-001',
  has_gemini_api_key: false,
  schedule_enabled: true,
  schedule_time: '04:00',
  schedule_last_run_at: null,
  schedule_next_run_at: null,
})
const probeSettingsOpen = ref(false)
const probeSettingsSaving = ref(false)
const probeSettingsForm = reactive({
  schedule_enabled: true,
  schedule_time: '04:00',
  gemini_enabled: false,
  gemini_api_key: '',
  clear_key: false,
})

const speedEnabledSources = computed(() => sources.value.filter((s) => s.speed_test_enabled && !s.paused))

const scopedSpeedNodes = computed(() => {
  return speedNodes.value.filter((n) => {
    if (!n.enabled || !n.speed_test_eligible || n.base_result.status !== 'pass') return false
    if (speedFilters.source_id !== 'all' && !n.source_ids.includes(Number(speedFilters.source_id))) {
      return false
    }
    return true
  })
})

const allSpeedIds = computed(() => scopedSpeedNodes.value.map((n) => n.id))
const untestedSpeedIds = computed(() =>
  scopedSpeedNodes.value
    .filter((n) => !n.speed_result || n.speed_result.status === 'stale')
    .map((n) => n.id),
)
const failedSpeedIds = computed(() =>
  scopedSpeedNodes.value.filter((n) => n.speed_result?.status === 'fail').map((n) => n.id),
)

const filteredSpeedNodes = computed(() => {
  const q = speedFilters.q.trim().toLowerCase()
  return scopedSpeedNodes.value.filter((n) => {
    if (q) {
      const hay = `${n.name} ${n.original_name} ${n.region} ${n.protocol} ${n.source_names.join(' ')}`.toLowerCase()
      if (!hay.includes(q)) return false
    }
    if (speedFilters.state === 'untested') return !n.speed_result || n.speed_result.status === 'stale'
    if (speedFilters.state === 'pass') return n.speed_result?.status === 'pass'
    if (speedFilters.state === 'fail') return n.speed_result?.status === 'fail'
    return true
  })
})

const speedStats = computed(() => {
  const eligible = speedNodes.value.filter(
    (n) => n.enabled && n.speed_test_eligible && n.base_result.status === 'pass',
  )
  const passed = eligible.filter((n) => n.speed_result?.status === 'pass')
  let peak: NodeItem | null = null
  let sumMBps = 0
  let sumMbps = 0
  for (const n of passed) {
    const mb = n.speed_result!.speed_mbps
    sumMBps += mb
    sumMbps += n.speed_result!.speed_megabits
    if (!peak || mb > (peak.speed_result?.speed_mbps || 0)) {
      peak = n
    }
  }
  return {
    eligibleCount: eligible.length,
    testedCount: passed.length,
    peakMBps: peak?.speed_result?.speed_mbps || 0,
    peakMbps: peak?.speed_result?.speed_megabits || 0,
    peakName: peak?.name || '',
    avgMBps: passed.length ? sumMBps / passed.length : 0,
    avgMbps: passed.length ? sumMbps / passed.length : 0,
  }
})

const speedBarMax = computed(() => Math.max(10, speedStats.value.peakMBps || 20))

async function loadSources() {
  try {
    const res = await api.listSources()
    sources.value = res.items
  } catch {
    // ignore
  }
}

async function loadNodes(silent = false) {
  if (!silent) loading.value = true
  try {
    const res = await api.listNodes({
      q: filters.q,
      source_id: filters.source_id,
      target: filters.target,
      work: filters.work,
      order: filters.order,
    })
    nodes.value = res.items
    runnerMeta.value = {
      runner_id: res.runner_id,
      address_family: res.address_family,
      rule_version: res.rule_version,
      runner_mode: res.runner_mode,
    }
  } catch (err: any) {
    if (!silent) message.error(err?.message || '加载节点列表失败')
  } finally {
    if (!silent) loading.value = false
  }
}

async function loadSpeedNodes(silent = false) {
  if (!silent) speedLoading.value = true
  try {
    const res = await api.listNodes({
      target: 'base',
      work: 'eligible',
      order: 'download',
    })
    speedNodes.value = res.items
  } catch (err: any) {
    if (!silent) message.error(err?.message || '加载测速节点失败')
  } finally {
    if (!silent) speedLoading.value = false
  }
}

async function trackProbeJob(job: Job, ids: string[] = [], isBatch = true) {
  if (isBatch) probingAll.value = true
  ids.forEach((id) => probingNodeIds.value.add(id))
  activeProbeJob.value = job

  try {
    const done = await waitForJob(
      job.id,
      (j) => {
        activeProbeJob.value = j
      },
      800,
    )
    if (done.status === 'success') {
      message.success(done.summary)
    } else {
      message.error(done.error || done.summary)
    }
    await Promise.all([loadNodes(true), loadSpeedNodes(true)])
    if (evidenceOpen.value && selectedNode.value && (!ids.length || ids.includes(selectedNode.value.id))) {
      await openEvidence(selectedNode.value.id)
    }
  } finally {
    if (isBatch) probingAll.value = false
    if (activeProbeJob.value?.id === job.id) {
      activeProbeJob.value = null
    }
    ids.forEach((id) => probingNodeIds.value.delete(id))
  }
}

async function probeNodes(ids: string[], isBatch = false) {
  if (!ids.length) {
    message.warning('当前筛选结果中没有可探测的启用节点')
    return
  }
  try {
    const { job } = await api.triggerProbeRun(ids)
    await trackProbeJob(job, ids, isBatch)
  } catch (err: any) {
    message.error(err?.message || '探测启动失败')
  }
}

function probeCurrentView() {
  const ids = nodes.value.filter((n) => n.enabled).map((n) => n.id)
  probeNodes(ids, true)
}

async function trackSpeedJob(job: Job, ids: string[] = [], isBatch = true) {
  if (isBatch) speedRunning.value = true
  ids.forEach((id) => speedNodeIds.value.add(id))
  activeSpeedJob.value = job

  try {
    let lastProgress = job.progress ?? -1
    const done = await waitForJob(
      job.id,
      (j) => {
        activeSpeedJob.value = j
        // Refresh table live whenever another node finishes!
        if (j.progress !== lastProgress) {
          lastProgress = j.progress
          loadSpeedNodes(true)
          loadNodes(true)
        }
      },
      1200,
    )
    if (done.status === 'success') {
      message.success(done.summary)
    } else {
      message.error(done.error || done.summary)
    }
    selectedSpeedKeys.value = []
    await Promise.all([loadNodes(true), loadSpeedNodes(true)])
    if (evidenceOpen.value && selectedNode.value && (!ids.length || ids.includes(selectedNode.value.id))) {
      await openEvidence(selectedNode.value.id)
    }
  } finally {
    if (isBatch) speedRunning.value = false
    if (activeSpeedJob.value?.id === job.id) {
      activeSpeedJob.value = null
    }
    ids.forEach((id) => speedNodeIds.value.delete(id))
  }
}

async function runSpeedTest(ids: string[], isBatch = false) {
  if (!ids.length) return
  try {
    const { job } = await api.triggerSpeedRun(ids)
    await trackSpeedJob(job, ids, isBatch)
  } catch (err: any) {
    message.error(err?.message || '下载测速启动失败')
  }
}

async function resumeRunningJobs() {
  try {
    const res = await api.listJobs()
    const runningProbe = res.items.find(
      (j) => j.type === 'probe_run' && (j.status === 'pending' || j.status === 'running'),
    )
    if (runningProbe && !activeProbeJob.value) {
      void trackProbeJob(runningProbe, [], true)
    }
    const runningSpeed = res.items.find(
      (j) => j.type === 'speed_test' && (j.status === 'pending' || j.status === 'running'),
    )
    if (runningSpeed && !activeSpeedJob.value) {
      void trackSpeedJob(runningSpeed, [], true)
    }
  } catch {
    // ignore
  }
}

function confirmSpeedBatch(ids: string[], label: string) {
  if (!ids.length) {
    message.warning('没有符合条件的可测速存活节点')
    return
  }
  Modal.confirm({
    title: `${label}（共 ${ids.length} 条节点）？`,
    content: `将严格串行逐条测速（单节点上限 25 MB / 6 秒），理论最大耗流约 ${ids.length * 25} MB。`,
    okText: '开始测速',
    cancelText: '取消',
    onOk: () => {
      void runSpeedTest(ids, true)
    },
  })
}

function speedTestSelected() {
  confirmSpeedBatch(selectedSpeedKeys.value, '测速所选节点')
}

function speedTestAll() {
  confirmSpeedBatch(allSpeedIds.value, '测试全部节点')
}

function speedTestUntested() {
  if (!untestedSpeedIds.value.length) {
    message.info('当前范围内没有未测速的节点')
    return
  }
  confirmSpeedBatch(untestedSpeedIds.value, '测试未测节点')
}

function speedTestFailed() {
  if (!failedSpeedIds.value.length) {
    message.info('当前范围内没有失败的节点')
    return
  }
  confirmSpeedBatch(failedSpeedIds.value, '重测失败节点')
}

async function openEvidence(nodeId: string) {
  evidenceOpen.value = true
  evidenceLoading.value = true
  try {
    const res = await api.getNode(nodeId)
    selectedNode.value = res.node
    nodeHistory.value = res.history
  } catch (err: any) {
    message.error(err?.message || '读取节点证据失败')
  } finally {
    evidenceLoading.value = false
  }
}

function confirmRevoke(node: NodeItem) {
  const next = !node.revoked
  Modal.confirm({
    title: next ? `显式撤销节点「${node.name}」？` : `恢复节点「${node.name}」？`,
    content: next
      ? '撤销后该节点会立即从实时订阅与中继端口中排除。'
      : '恢复后该节点将重新参与探测与实时订阅分发。',
    okText: '确认',
    okType: next ? 'danger' : 'primary',
    cancelText: '取消',
    async onOk() {
      await api.revokeNode(node.id, next, next ? '管理员手动撤销' : '')
      message.success(next ? '节点已撤销' : '节点已恢复')
      await Promise.all([loadNodes(), loadSpeedNodes(true)])
      await openEvidence(node.id)
    },
  })
}

function reasonHint(r: ProbeResultView | undefined): string {
  if (!r) return ''
  if (r.status === 'pass') return r.exit_evidence || ''
  if (r.status === 'stale') return r.stale_reason || '结果已过期'
  return r.reason_detail || r.reason_code || ''
}

function compareLatency(a: NodeItem, b: NodeItem, sortOrder?: 'ascend' | 'descend' | null): number {
  const va = a.enabled && a.latency_ms !== null ? a.latency_ms : null
  const vb = b.enabled && b.latency_ms !== null ? b.latency_ms : null
  if (va === null && vb === null) return 0
  if (va === null) return sortOrder === 'descend' ? -1 : 1
  if (vb === null) return sortOrder === 'descend' ? 1 : -1
  return va - vb
}

function compareDownload(a: NodeItem, b: NodeItem, sortOrder?: 'ascend' | 'descend' | null): number {
  const va = a.speed_result?.status === 'pass' ? a.speed_result.speed_mbps : null
  const vb = b.speed_result?.status === 'pass' ? b.speed_result.speed_mbps : null
  if (va === null && vb === null) return 0
  if (va === null) return sortOrder === 'descend' ? -1 : 1
  if (vb === null) return sortOrder === 'descend' ? 1 : -1
  return va - vb
}

const probeColumns = [
  { title: '节点', key: 'node', width: 240 },
  { title: '通用测活', key: 'base', width: 145 },
  {
    title: 'HTTPS 延迟',
    key: 'latency',
    width: 115,
    sorter: compareLatency,
    sortDirections: ['ascend', 'descend'] as ('ascend' | 'descend')[],
  },
  {
    title: '下载速度',
    key: 'download',
    width: 170,
    sorter: compareDownload,
    sortDirections: ['descend', 'ascend'] as ('ascend' | 'descend')[],
  },
  { title: 'ChatGPT', key: 'gpt', width: 165 },
  { title: 'Gemini', key: 'gem', width: 165 },
  { title: '最近探测', key: 'checked', width: 110 },
  { title: '操作', key: 'actions', width: 165, align: 'right' as const },
]

const speedColumns = [
  { title: '节点', key: 'node', width: 280 },
  {
    title: 'HTTPS 延迟',
    key: 'latency',
    width: 120,
    sorter: compareLatency,
    sortDirections: ['ascend', 'descend'] as ('ascend' | 'descend')[],
  },
  {
    title: '下载速度',
    key: 'download',
    width: 270,
    sorter: compareDownload,
    sortDirections: ['descend', 'ascend'] as ('ascend' | 'descend')[],
  },
  { title: '采样量 / 耗时', key: 'sample', width: 145 },
  { title: '测速时间', key: 'tested_at', width: 120 },
  { title: '操作', key: 'actions', width: 110, align: 'right' as const },
]

watch(
  () => [filters.source_id, filters.target, filters.work, filters.order],
  () => {
    loadNodes()
  },
)

watch(activeTab, (tab) => {
  if (tab === 'speed') {
    loadSpeedNodes()
  }
})

let searchTimer: number | null = null
function onSearchInput() {
  if (searchTimer) window.clearTimeout(searchTimer)
  searchTimer = window.setTimeout(loadNodes, 250)
}

async function loadProbeSettings() {
  try {
    probeSettings.value = await api.getProbeSettings()
  } catch {
    // ignore
  }
}

function openProbeSettings() {
  probeSettingsForm.schedule_enabled = probeSettings.value.schedule_enabled
  probeSettingsForm.schedule_time = probeSettings.value.schedule_time || '04:00'
  probeSettingsForm.gemini_enabled = probeSettings.value.gemini_embed_enabled
  probeSettingsForm.gemini_api_key = ''
  probeSettingsForm.clear_key = false
  probeSettingsOpen.value = true
}

async function saveProbeSettings() {
  if (
    probeSettingsForm.gemini_enabled &&
    !probeSettingsForm.gemini_api_key.trim() &&
    (!probeSettings.value.has_gemini_api_key || probeSettingsForm.clear_key)
  ) {
    message.warning('开启 Gemini Embedding 实测前请先填写 Gemini API Key')
    return
  }
  probeSettingsSaving.value = true
  try {
    probeSettings.value = await api.updateProbeSettings({
      schedule_enabled: probeSettingsForm.schedule_enabled,
      schedule_time: probeSettingsForm.schedule_time || '04:00',
      gemini_embed_enabled: probeSettingsForm.gemini_enabled,
      gemini_api_key: probeSettingsForm.gemini_api_key.trim() || undefined,
      clear_gemini_api_key: probeSettingsForm.clear_key,
    })
    probeSettingsOpen.value = false
    message.success('探测设置已保存')
  } catch (err: any) {
    message.error(err?.message || '保存探测设置失败')
  } finally {
    probeSettingsSaving.value = false
  }
}

onMounted(() => {
  loadSources()
  loadNodes()
  loadSpeedNodes(true)
  loadProbeSettings()
  resumeRunningJobs()
})
</script>

<template>
  <header class="ld-pagehead">
    <div style="display: flex; align-items: center; gap: 16px; flex-wrap: wrap">
      <h1 style="margin: 0">节点探测</h1>
      <a-segmented
        v-model:value="activeTab"
        :options="[
          { label: '连通性探测', value: 'probe' },
          { label: `下载测速 (${speedStats.eligibleCount})`, value: 'speed' },
        ]"
      />
    </div>

    <a-space v-if="activeTab === 'probe'" wrap>
      <a-button @click="openProbeSettings">
        <template #icon><SettingOutlined /></template>
        探测设置
        <a-tag
          v-if="probeSettings.schedule_enabled"
          color="green"
          style="margin: 0 0 0 6px; line-height: 16px; font-size: 11px"
        >
          每日 {{ probeSettings.schedule_time }}
        </a-tag>
        <a-tag
          v-if="probeSettings.gemini_embed_enabled"
          color="blue"
          style="margin: 0 0 0 4px; line-height: 16px; font-size: 11px"
        >
          Embedding
        </a-tag>
      </a-button>
      <a-button type="primary" :loading="probingAll" @click="probeCurrentView">
        <template #icon><ThunderboltOutlined /></template>
        重测当前结果
      </a-button>
    </a-space>

    <a-space v-else wrap>
      <a-button
        v-if="selectedSpeedKeys.length"
        type="primary"
        :loading="speedRunning"
        @click="speedTestSelected"
      >
        <template #icon><DashboardOutlined /></template>
        测速所选 ({{ selectedSpeedKeys.length }})
      </a-button>
      <a-button
        :type="selectedSpeedKeys.length ? 'default' : 'primary'"
        :loading="speedRunning"
        :disabled="!allSpeedIds.length"
        @click="speedTestAll"
      >
        <template #icon><DashboardOutlined /></template>
        测试全部节点 ({{ allSpeedIds.length }})
      </a-button>
      <a-button
        :loading="speedRunning"
        :disabled="!untestedSpeedIds.length"
        @click="speedTestUntested"
      >
        测试未测节点 ({{ untestedSpeedIds.length }})
      </a-button>
      <a-button
        v-if="failedSpeedIds.length"
        :loading="speedRunning"
        @click="speedTestFailed"
      >
        重测失败 ({{ failedSpeedIds.length }})
      </a-button>
    </a-space>
  </header>

  <!-- Live Test Progress (Connectivity Probe / Download Speed Test) -->
  <div v-if="activeProbeJob" class="ld-callout" style="margin-bottom: 14px">
    <div style="display: flex; justify-content: space-between; margin-bottom: 6px">
      <strong>{{ activeProbeJob.summary }}</strong>
      <span class="ld-tiny">{{ activeProbeJob.progress }} / {{ activeProbeJob.total }}</span>
    </div>
    <a-progress
      :percent="activeProbeJob.total ? Math.round((activeProbeJob.progress / activeProbeJob.total) * 100) : 0"
      status="active"
      size="small"
      style="margin-bottom: 0"
    />
  </div>

  <div v-if="activeSpeedJob" class="ld-callout" style="margin-bottom: 14px">
    <div style="display: flex; justify-content: space-between; margin-bottom: 6px">
      <strong>{{ activeSpeedJob.summary }}</strong>
      <span class="ld-tiny">{{ activeSpeedJob.progress }} / {{ activeSpeedJob.total }}</span>
    </div>
    <a-progress
      :percent="activeSpeedJob.total ? Math.round((activeSpeedJob.progress / activeSpeedJob.total) * 100) : 0"
      status="active"
      size="small"
      style="margin-bottom: 0"
    />
  </div>

  <!-- TAB 1: Connectivity & AI Region Probes -->
  <template v-if="activeTab === 'probe'">
    <div style="display: flex; flex-wrap: wrap; gap: 10px; margin-bottom: 14px">
      <a-input
        v-model:value="filters.q"
        placeholder="搜索节点名称、地区、协议、来源…"
        allow-clear
        style="width: 250px"
        @input="onSearchInput"
        @change="onSearchInput"
      />
      <a-select v-model:value="filters.source_id" style="width: 165px">
        <a-select-option value="all">全部来源</a-select-option>
        <a-select-option v-for="s in sources" :key="s.id" :value="String(s.id)">
          {{ s.name }}
        </a-select-option>
      </a-select>
      <a-select v-model:value="filters.target" style="width: 150px">
        <a-select-option value="base">通用测活</a-select-option>
        <a-select-option value="gpt">ChatGPT</a-select-option>
        <a-select-option value="gem">Gemini</a-select-option>
      </a-select>
      <a-select v-model:value="filters.work" style="width: 165px">
        <a-select-option value="all">全部启用</a-select-option>
        <a-select-option value="todo">任一结果待处理</a-select-option>
        <a-select-option value="eligible">当前维度可入组</a-select-option>
        <a-select-option value="fail">当前维度失败</a-select-option>
        <a-select-option value="stale">当前维度过期</a-select-option>
        <a-select-option value="unknown">当前维度未知</a-select-option>
        <a-select-option value="paused">已停用 / 已撤销</a-select-option>
      </a-select>
      <a-select v-model:value="filters.order" style="width: 165px">
        <a-select-option value="name">默认顺序</a-select-option>
        <a-select-option value="speed">延迟从低到高</a-select-option>
        <a-select-option value="download">下载速度从高到低</a-select-option>
      </a-select>
    </div>

    <section class="ld-panel">
      <div class="ld-ph">
        <h2>检测矩阵</h2>
        <span class="ld-chip">{{ nodes.length }} 条</span>
      </div>

      <a-table
        :loading="loading"
        :columns="probeColumns"
        :data-source="nodes"
        :pagination="{ pageSize: 20, showSizeChanger: true, pageSizeOptions: ['20', '50', '100'], showTotal: (t: number) => `共 ${t} 条` }"
        row-key="id"
        :scroll="{ x: 1120 }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'node'">
            <strong>{{ record.name }}</strong>
            <div v-if="record.original_name && record.original_name !== record.name" class="ld-tiny">
              原名：{{ record.original_name }}
            </div>
            <div class="ld-tiny">
              {{ record.source_names.join(' / ') }} · {{ record.region }} · {{ record.protocol }} · r{{ record.revision }}
            </div>
          </template>

          <template v-else-if="column.key === 'base'">
            <StatusChip v-if="record.revoked" status="revoked" />
            <StatusChip v-else-if="!record.enabled" status="paused" />
            <template v-else>
              <StatusChip :status="record.base_result.status" />
              <div v-if="reasonHint(record.base_result)" class="ld-tiny" style="margin-top: 3px">
                {{ reasonHint(record.base_result) }}
              </div>
            </template>
          </template>

          <template v-else-if="column.key === 'latency'">
            <span style="font-variant-numeric: tabular-nums; font-weight: 600">
              {{ record.enabled && record.latency_ms !== null ? `${record.latency_ms} ms` : '—' }}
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
            <template v-else-if="record.speed_result && record.speed_result.status === 'stale'">
              <StatusChip status="stale" />
              <div class="ld-tiny" style="margin-top: 2px">
                {{ record.speed_result.speed_mbps.toFixed(1) }} MB/s
              </div>
            </template>
            <template v-else-if="record.speed_result && record.speed_result.status === 'fail'">
              <StatusChip status="fail" />
              <div v-if="record.speed_result.error_detail" class="ld-tiny" style="margin-top: 2px">
                {{ record.speed_result.error_detail }}
              </div>
            </template>
            <span v-else class="ld-tiny">—</span>
          </template>

          <template v-else-if="column.key === 'gpt'">
            <StatusChip v-if="!record.enabled" :status="record.revoked ? 'revoked' : 'paused'" />
            <template v-else>
              <StatusChip :status="record.chatgpt_result.status" />
              <div v-if="reasonHint(record.chatgpt_result)" class="ld-tiny" style="margin-top: 3px">
                {{ reasonHint(record.chatgpt_result) }}
              </div>
            </template>
          </template>

          <template v-else-if="column.key === 'gem'">
            <StatusChip v-if="!record.enabled" :status="record.revoked ? 'revoked' : 'paused'" />
            <template v-else>
              <StatusChip :status="record.gemini_result.status" />
              <div v-if="reasonHint(record.gemini_result)" class="ld-tiny" style="margin-top: 3px">
                {{ reasonHint(record.gemini_result) }}
              </div>
            </template>
          </template>

          <template v-else-if="column.key === 'checked'">
            <span class="ld-tiny">{{ formatDateTime(record.last_checked_at) }}</span>
          </template>

          <template v-else-if="column.key === 'actions'">
            <a-space :size="4">
              <a-button type="link" size="small" @click="openEvidence(record.id)">证据</a-button>
              <a-button
                v-if="record.enabled"
                type="link"
                size="small"
                :loading="probingNodeIds.has(record.id)"
                @click="probeNodes([record.id])"
              >
                重测
              </a-button>
              <a-button
                v-if="record.enabled && record.speed_test_eligible && record.base_result.status === 'pass'"
                type="link"
                size="small"
                :loading="speedNodeIds.has(record.id)"
                @click="runSpeedTest([record.id])"
              >
                测速
              </a-button>
            </a-space>
          </template>
        </template>
      </a-table>
    </section>
  </template>

  <!-- TAB 2: Dedicated Download Speed Test Workbench -->
  <template v-else>
    <!-- Empty state if no source opted into speed test -->
    <section v-if="!speedEnabledSources.length" class="ld-panel">
      <div class="ld-pbody" style="padding: 40px 20px; text-align: center">
        <a-empty description="尚未有订阅开启下载测速">
          <a-button type="primary" @click="router.push('/sources')">前往「订阅来源」开启</a-button>
        </a-empty>
      </div>
    </section>

    <template v-else>
      <!-- Compact Speed KPI Cards -->
      <div class="ld-kpi-grid" style="margin-bottom: 14px">
        <div class="ld-kpi-card" style="cursor: default">
          <div class="ld-kpi-label"><span>可测存活节点</span></div>
          <div class="ld-kpi-num">{{ speedStats.eligibleCount }}</div>
          <div class="ld-tiny">来自 {{ speedEnabledSources.map((s) => s.name).join('、') }}</div>
        </div>
        <div class="ld-kpi-card" style="cursor: default">
          <div class="ld-kpi-label"><span>已完成测速</span></div>
          <div class="ld-kpi-num">{{ speedStats.testedCount }} / {{ speedStats.eligibleCount }}</div>
        </div>
        <div class="ld-kpi-card" style="cursor: default">
          <div class="ld-kpi-label"><span>峰值下载</span></div>
          <div class="ld-kpi-num" style="color: #097154">
            {{ speedStats.peakMBps ? `${speedStats.peakMBps.toFixed(1)} MB/s` : '—' }}
          </div>
          <div class="ld-tiny" v-if="speedStats.peakMBps">
            ({{ Math.round(speedStats.peakMbps) }} Mbps) · {{ speedStats.peakName }}
          </div>
        </div>
        <div class="ld-kpi-card" style="cursor: default">
          <div class="ld-kpi-label"><span>平均下载</span></div>
          <div class="ld-kpi-num">
            {{ speedStats.avgMBps ? `${speedStats.avgMBps.toFixed(1)} MB/s` : '—' }}
          </div>
          <div class="ld-tiny" v-if="speedStats.avgMBps">
            ({{ Math.round(speedStats.avgMbps) }} Mbps)
          </div>
        </div>
      </div>

      <!-- Speed Filters -->
      <div style="display: flex; flex-wrap: wrap; gap: 10px; margin-bottom: 14px">
        <a-input
          v-model:value="speedFilters.q"
          placeholder="搜索节点名称、地区、协议…"
          allow-clear
          style="width: 240px"
        />
        <a-select v-model:value="speedFilters.source_id" style="width: 165px">
          <a-select-option value="all">全部可测来源</a-select-option>
          <a-select-option v-for="s in speedEnabledSources" :key="s.id" :value="String(s.id)">
            {{ s.name }}
          </a-select-option>
        </a-select>
        <a-select v-model:value="speedFilters.state" style="width: 145px">
          <a-select-option value="all">全部状态</a-select-option>
          <a-select-option value="untested">待测速</a-select-option>
          <a-select-option value="pass">已测通过</a-select-option>
          <a-select-option value="fail">测速失败</a-select-option>
        </a-select>
      </div>

      <section class="ld-panel">
        <div class="ld-ph">
          <h2>下载测速列表</h2>
          <a-space>
            <span class="ld-chip">{{ filteredSpeedNodes.length }} 条</span>
            <span class="ld-chip blue">串行 · 25 MB / 6s 封顶</span>
          </a-space>
        </div>

        <a-table
          :loading="speedLoading"
          :columns="speedColumns"
          :data-source="filteredSpeedNodes"
          :pagination="{ pageSize: 20, showSizeChanger: true, pageSizeOptions: ['20', '50', '100'], showTotal: (t: number) => `共 ${t} 条` }"
          row-key="id"
          :row-selection="{
            selectedRowKeys: selectedSpeedKeys,
            onChange: (keys: (string | number)[]) => (selectedSpeedKeys = keys.map(String)),
          }"
          :scroll="{ x: 960 }"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'node'">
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
                <div style="display: flex; align-items: baseline; gap: 6px">
                  <strong style="font-variant-numeric: tabular-nums; color: #097154; font-size: 14px">
                    {{ record.speed_result.speed_mbps.toFixed(1) }} MB/s
                  </strong>
                  <span class="ld-tiny" style="font-variant-numeric: tabular-nums">
                    ({{ Math.round(record.speed_result.speed_megabits) }} Mbps)
                  </span>
                </div>
                <a-progress
                  :percent="Math.min(100, Math.round((record.speed_result.speed_mbps / speedBarMax) * 100))"
                  :show-info="false"
                  size="small"
                  stroke-color="#097154"
                  style="margin: 2px 0 0; max-width: 210px"
                />
              </template>
              <template v-else-if="record.speed_result && record.speed_result.status === 'stale'">
                <StatusChip status="stale" />
                <span class="ld-tiny" style="margin-left: 6px">
                  {{ record.speed_result.speed_mbps.toFixed(1) }} MB/s ({{ Math.round(record.speed_result.speed_megabits) }} Mbps)
                </span>
              </template>
              <template v-else-if="record.speed_result && record.speed_result.status === 'fail'">
                <StatusChip status="fail" />
                <div v-if="record.speed_result.error_detail" class="ld-tiny" style="margin-top: 2px">
                  {{ record.speed_result.error_detail }}
                </div>
              </template>
              <span v-else class="ld-tiny">待测速</span>
            </template>

            <template v-else-if="column.key === 'sample'">
              <span
                v-if="record.speed_result && record.speed_result.bytes > 0"
                class="ld-tiny"
                style="font-variant-numeric: tabular-nums"
              >
                {{ (record.speed_result.bytes / (1024 * 1024)).toFixed(1) }} MB /
                {{ (record.speed_result.duration_ms / 1000).toFixed(1) }}s
              </span>
              <span v-else class="ld-tiny">—</span>
            </template>

            <template v-else-if="column.key === 'tested_at'">
              <span class="ld-tiny">{{ formatDateTime(record.speed_result?.tested_at) }}</span>
            </template>

            <template v-else-if="column.key === 'actions'">
              <a-button
                type="link"
                size="small"
                :loading="speedNodeIds.has(record.id)"
                @click="runSpeedTest([record.id])"
              >
                测速
              </a-button>
            </template>
          </template>
        </a-table>
      </section>
    </template>
  </template>

  <!-- Node Evidence & History Drawer -->
  <a-drawer
    v-model:open="evidenceOpen"
    :title="selectedNode?.name || '探测证据'"
    :width="560"
  >
    <a-spin :spinning="evidenceLoading">
      <template v-if="selectedNode">
        <div class="ld-callout" style="margin-bottom: 14px">
          <div>
            <strong>{{ selectedNode.id }}</strong> · 版本 r{{ selectedNode.revision }} ·
            {{ selectedNode.protocol }} · {{ selectedNode.server_masked }}:{{ selectedNode.port }}
          </div>
          <div v-if="selectedNode.original_name && selectedNode.original_name !== selectedNode.name" class="ld-tiny" style="margin-top: 4px">
            原始节点名：{{ selectedNode.original_name }}
          </div>
          <div class="ld-tiny" style="margin-top: 4px">
            归属来源：{{ selectedNode.source_names.join('、') }} · 规则 {{ runnerMeta.rule_version }}
          </div>
        </div>

        <div class="ld-panel" style="margin-bottom: 16px">
          <div class="ld-pbody">
            <div class="ld-actionrow">
              <div>
                <strong>通用测活 (base)</strong>
                <div class="ld-tiny">{{ selectedNode.base_result.reason_detail || selectedNode.base_result.stale_reason || '—' }}</div>
              </div>
              <StatusChip :status="selectedNode.base_result.status" />
            </div>
            <div class="ld-actionrow">
              <div>
                <strong>ChatGPT 地区探测</strong>
                <div class="ld-tiny">{{ selectedNode.chatgpt_result.reason_detail || selectedNode.chatgpt_result.stale_reason || '—' }}</div>
                <div v-if="selectedNode.chatgpt_result.exit_evidence" class="ld-tiny">
                  出口证据：<code>{{ selectedNode.chatgpt_result.exit_evidence }}</code>
                </div>
              </div>
              <StatusChip :status="selectedNode.chatgpt_result.status" />
            </div>
            <div class="ld-actionrow">
              <div>
                <strong>Gemini 地区探测</strong>
                <div class="ld-tiny">{{ selectedNode.gemini_result.reason_detail || selectedNode.gemini_result.stale_reason || '—' }}</div>
                <div v-if="selectedNode.gemini_result.exit_evidence" class="ld-tiny">
                  出口证据：<code>{{ selectedNode.gemini_result.exit_evidence }}</code>
                </div>
              </div>
              <StatusChip :status="selectedNode.gemini_result.status" />
            </div>
            <div class="ld-actionrow" v-if="selectedNode.speed_result">
              <div>
                <strong>下载速度</strong>
                <div class="ld-tiny">
                  <template v-if="selectedNode.speed_result.status === 'pass' || selectedNode.speed_result.status === 'stale'">
                    {{ selectedNode.speed_result.speed_mbps.toFixed(1) }} MB/s ({{ Math.round(selectedNode.speed_result.speed_megabits) }} Mbps) ·
                    {{ (selectedNode.speed_result.bytes / (1024 * 1024)).toFixed(1) }} MB / {{ (selectedNode.speed_result.duration_ms / 1000).toFixed(1) }}s
                  </template>
                  <template v-else>
                    {{ selectedNode.speed_result.error_detail || '测速失败' }}
                  </template>
                </div>
              </div>
              <StatusChip :status="selectedNode.speed_result.status" />
            </div>
          </div>
        </div>

        <a-space style="margin-bottom: 18px" wrap>
          <a-button
            v-if="selectedNode.enabled"
            type="primary"
            :loading="probingNodeIds.has(selectedNode.id)"
            @click="probeNodes([selectedNode.id])"
          >
            立即重新探测
          </a-button>
          <a-button
            v-if="selectedNode.enabled && selectedNode.speed_test_eligible && selectedNode.base_result.status === 'pass'"
            :loading="speedNodeIds.has(selectedNode.id)"
            @click="runSpeedTest([selectedNode.id])"
          >
            下载测速
          </a-button>
          <a-button :danger="!selectedNode.revoked" @click="confirmRevoke(selectedNode)">
            {{ selectedNode.revoked ? '恢复节点' : '显式撤销节点' }}
          </a-button>
        </a-space>

        <h3 style="font-size: 14px; font-weight: 700; margin-bottom: 10px">历史记录</h3>
        <a-table
          :data-source="nodeHistory"
          :pagination="{ pageSize: 8, showTotal: (t: number) => `共 ${t} 条` }"
          size="small"
          row-key="id"
          :columns="[
            { title: '目标', key: 'target', width: 95 },
            { title: '状态', key: 'status', width: 75 },
            { title: '原因', key: 'reason' },
            { title: '时间', key: 'time', width: 100 },
          ]"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'target'">
              {{ record.target === 'base' ? '通用测活' : record.target === 'chatgpt_web' ? 'ChatGPT' : 'Gemini' }}
            </template>
            <template v-else-if="column.key === 'status'">
              <StatusChip :status="record.status" />
            </template>
            <template v-else-if="column.key === 'reason'">
              <span class="ld-tiny">{{ record.reason_detail || record.reason_code }}</span>
            </template>
            <template v-else-if="column.key === 'time'">
              <span class="ld-tiny">{{ formatDateTime(record.checked_at) }}</span>
            </template>
          </template>
        </a-table>
      </template>
    </a-spin>
  </a-drawer>

  <!-- Probe Settings Modal (Daily Schedule + Gemini Embedding Verification) -->
  <a-modal
    v-model:open="probeSettingsOpen"
    title="探测设置"
    ok-text="保存配置"
    cancel-text="取消"
    :confirm-loading="probeSettingsSaving"
    :width="500"
    @ok="saveProbeSettings"
  >
    <a-form layout="vertical" style="margin-top: 12px">
      <a-divider orientation="left" style="margin: 0 0 12px; font-size: 13px">定时自动探测</a-divider>

      <a-row :gutter="12" align="middle">
        <a-col :span="12">
          <a-form-item label="每日自动全量探测">
            <a-space align="center">
              <a-switch v-model:checked="probeSettingsForm.schedule_enabled" />
              <span class="ld-tiny">{{ probeSettingsForm.schedule_enabled ? '已开启' : '已关闭' }}</span>
            </a-space>
          </a-form-item>
        </a-col>
        <a-col :span="12">
          <a-form-item label="每天执行时间">
            <a-time-picker
              v-model:value="probeSettingsForm.schedule_time"
              format="HH:mm"
              value-format="HH:mm"
              :disabled="!probeSettingsForm.schedule_enabled"
              :allow-clear="false"
              style="width: 100%"
            />
          </a-form-item>
        </a-col>
      </a-row>

      <div class="ld-tiny" style="margin: -6px 0 14px">
        <span v-if="probeSettings.schedule_enabled && probeSettings.schedule_next_run_at">
          下次自动探测：{{ formatDateTime(probeSettings.schedule_next_run_at) }}
        </span>
        <span v-if="probeSettings.schedule_last_run_at" style="margin-left: 12px">
          上次定时执行：{{ formatDateTime(probeSettings.schedule_last_run_at) }}
        </span>
      </div>

      <a-divider orientation="left" style="margin: 4px 0 12px; font-size: 13px">Gemini Embedding 实测</a-divider>

      <a-form-item label="使用 Gemini API Key 进行两重实测">
        <a-space align="center">
          <a-switch v-model:checked="probeSettingsForm.gemini_enabled" />
          <span class="ld-tiny">
            {{ probeSettingsForm.gemini_enabled ? '开启：先检出口地区，支持的地区再调用 embedContent 实测' : '关闭：仅使用出口地区检测' }}
          </span>
        </a-space>
      </a-form-item>

      <a-form-item label="测试模型">
        <a-input :value="probeSettings.gemini_embed_model || 'gemini-embedding-001'" disabled />
      </a-form-item>

      <a-form-item
        :label="
          probeSettings.has_gemini_api_key
            ? `Gemini API Key（当前：${probeSettings.gemini_api_key_masked}，留空保持不变）`
            : 'Gemini API Key'
        "
      >
        <a-input-password
          v-model:value="probeSettingsForm.gemini_api_key"
          :disabled="probeSettingsForm.clear_key"
          placeholder="AIza..."
          autocomplete="off"
        />
      </a-form-item>

      <a-checkbox v-if="probeSettings.has_gemini_api_key" v-model:checked="probeSettingsForm.clear_key">
        清除已保存的 API Key
      </a-checkbox>
    </a-form>
  </a-modal>
</template>
