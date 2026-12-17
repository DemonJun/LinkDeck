<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { message, Modal } from 'ant-design-vue'
import { PlusOutlined, ReloadOutlined, DeleteOutlined, EditOutlined, RadarChartOutlined } from '@ant-design/icons-vue'
import { api, daysUntil, formatBytes, formatDateTime, waitForJob } from '@/api/client'
import StatusChip from '@/components/StatusChip.vue'
import type { NodeItem, ParserType, ProbeResultView, Source, SourceSnapshot, SourceType } from '@/types'

const router = useRouter()

const loading = ref(false)
const sources = ref<Source[]>([])
const syncingIds = ref<Set<number>>(new Set())

// Add modal
const addOpen = ref(false)
const addLoading = ref(false)
const addForm = reactive({
  name: '',
  type: 'url' as SourceType,
  parser: 'auto' as ParserType,
  node_prefix: '',
  speed_test_enabled: false,
  url: '',
  payload: '',
  tagsText: '',
  interval_minutes: 360,
  sync_now: true,
})

// Edit modal
const editOpen = ref(false)
const editLoading = ref(false)
const editForm = reactive({
  id: 0,
  type: 'url' as SourceType,
  masked_host: '',
  name: '',
  parser: 'auto' as ParserType,
  node_prefix: '',
  speed_test_enabled: false,
  url: '',
  payload: '',
  tagsText: '',
  interval_minutes: 360,
  sync_after_save: false,
})

// Detail modal
const detailOpen = ref(false)
const detailSource = ref<Source | null>(null)
const detailSnapshots = ref<SourceSnapshot[]>([])
const detailNodes = ref<NodeItem[]>([])
const detailLoading = ref(false)
const detailTab = ref<'nodes' | 'snapshots'>('nodes')
const detailNodeFilter = reactive({
  q: '',
  state: 'all' as 'all' | 'pass' | 'fail' | 'unknown' | 'speed',
  order: 'default' as 'default' | 'latency' | 'download',
})

async function load() {
  loading.value = true
  try {
    const res = await api.listSources()
    sources.value = res.items
  } catch (err: any) {
    message.error(err?.message || '加载来源失败')
  } finally {
    loading.value = false
  }
}

async function handleCreate() {
  if (!addForm.name.trim()) {
    message.warning('请填写来源名称')
    return
  }
  addLoading.value = true
  try {
    const tags = addForm.tagsText
      .split(/[,，\s]+/)
      .map((s) => s.trim())
      .filter(Boolean)
    const { source, job } = await api.createSource({
      name: addForm.name.trim(),
      type: addForm.type,
      parser: addForm.parser,
      node_prefix: addForm.node_prefix.trim(),
      speed_test_enabled: addForm.speed_test_enabled,
      url: addForm.type === 'url' ? addForm.url.trim() : undefined,
      payload: addForm.type !== 'url' ? addForm.payload : undefined,
      tags,
      interval_minutes: addForm.type === 'url' ? addForm.interval_minutes : 0,
      sync_now: addForm.sync_now,
    })
    addOpen.value = false
    resetAddForm()
    message.success(`已添加来源「${source.name}」`)
    await load()
    if (job) {
      trackSyncJob(source.id, job.id)
    }
  } catch (err: any) {
    message.error(err?.message || '添加来源失败')
  } finally {
    addLoading.value = false
  }
}

function resetAddForm() {
  addForm.name = ''
  addForm.type = 'url'
  addForm.parser = 'auto'
  addForm.node_prefix = ''
  addForm.speed_test_enabled = false
  addForm.url = ''
  addForm.payload = ''
  addForm.tagsText = ''
  addForm.interval_minutes = 360
  addForm.sync_now = true
}

async function triggerSync(src: Source) {
  if (src.paused || syncingIds.value.has(src.id)) return
  try {
    const { job } = await api.syncSource(src.id)
    message.info(`已提交「${src.name}」同步任务`)
    trackSyncJob(src.id, job.id)
  } catch (err: any) {
    message.error(err?.message || '提交同步失败')
  }
}

async function trackSyncJob(sourceId: number, jobId: string) {
  syncingIds.value.add(sourceId)
  try {
    const finalJob = await waitForJob(jobId)
    if (finalJob.status === 'success') {
      message.success(finalJob.summary)
    } else {
      message.error(finalJob.error || finalJob.summary)
    }
    await load()
    if (detailOpen.value && detailSource.value?.id === sourceId) {
      await openDetail(sourceId, false)
    }
  } finally {
    syncingIds.value.delete(sourceId)
  }
}

function openEdit(src: Source) {
  editForm.id = src.id
  editForm.type = src.type
  editForm.masked_host = src.masked_host
  editForm.name = src.name
  editForm.parser = src.parser
  editForm.node_prefix = src.node_prefix || ''
  editForm.speed_test_enabled = !!src.speed_test_enabled
  editForm.url = ''
  editForm.payload = ''
  editForm.tagsText = (src.tags || []).join(', ')
  editForm.interval_minutes = src.interval_minutes
  editForm.sync_after_save = false
  editOpen.value = true
}

async function handleEdit() {
  if (!editForm.name.trim()) {
    message.warning('请填写来源名称')
    return
  }
  editLoading.value = true
  try {
    const tags = editForm.tagsText
      .split(/[,，\s]+/)
      .map((s) => s.trim())
      .filter(Boolean)
    const body: Parameters<typeof api.updateSource>[1] = {
      name: editForm.name.trim(),
      parser: editForm.parser,
      node_prefix: editForm.node_prefix.trim(),
      speed_test_enabled: editForm.speed_test_enabled,
      tags,
      interval_minutes: editForm.type === 'url' ? editForm.interval_minutes : 0,
    }
    if (editForm.type === 'url' && editForm.url.trim()) {
      body.url = editForm.url.trim()
    }
    if (editForm.type !== 'url' && editForm.payload.trim()) {
      body.payload = editForm.payload
    }
    const { source } = await api.updateSource(editForm.id, body)
    editOpen.value = false
    message.success(`已更新来源「${source.name}」`)
    await load()
    if (detailOpen.value && detailSource.value?.id === source.id) {
      await openDetail(source.id, false)
    }
    if (editForm.sync_after_save && !source.paused) {
      await triggerSync(source)
    }
  } catch (err: any) {
    message.error(err?.message || '更新来源失败')
  } finally {
    editLoading.value = false
  }
}

async function openDetail(id: number, resetTab = true) {
  detailOpen.value = true
  detailLoading.value = true
  if (resetTab) {
    detailTab.value = 'nodes'
    detailNodeFilter.q = ''
    detailNodeFilter.state = 'all'
    detailNodeFilter.order = 'default'
  }
  try {
    const [srcRes, nodesRes] = await Promise.all([
      api.getSource(id),
      api.listNodes({ source_id: String(id), work: 'any', order: 'name' }),
    ])
    detailSource.value = srcRes.source
    detailSnapshots.value = srcRes.snapshots
    detailNodes.value = nodesRes.items
  } catch (err: any) {
    message.error(err?.message || '获取详情失败')
  } finally {
    detailLoading.value = false
  }
}

const detailNodeStats = computed(() => {
  const list = detailNodes.value
  let basePass = 0
  let gptPass = 0
  let gemPass = 0
  let peakMBps = 0
  let peakMbps = 0
  for (const n of list) {
    if (n.enabled && n.base_result?.status === 'pass') basePass++
    if (n.enabled && n.chatgpt_result?.status === 'pass') gptPass++
    if (n.enabled && n.gemini_result?.status === 'pass') gemPass++
    if (n.speed_result?.status === 'pass' && n.speed_result.speed_mbps > peakMBps) {
      peakMBps = n.speed_result.speed_mbps
      peakMbps = n.speed_result.speed_megabits
    }
  }
  return { total: list.length, basePass, gptPass, gemPass, peakMBps, peakMbps }
})

const filteredDetailNodes = computed(() => {
  const q = detailNodeFilter.q.trim().toLowerCase()
  const list = detailNodes.value.filter((n) => {
    if (q) {
      const hay = `${n.name} ${n.original_name} ${n.region} ${n.protocol}`.toLowerCase()
      if (!hay.includes(q)) return false
    }
    if (detailNodeFilter.state === 'pass') return n.enabled && n.base_result?.status === 'pass'
    if (detailNodeFilter.state === 'fail') return n.enabled && n.base_result?.status === 'fail'
    if (detailNodeFilter.state === 'unknown') {
      return n.enabled && (!n.base_result || n.base_result.status === 'unknown' || n.base_result.status === 'stale')
    }
    if (detailNodeFilter.state === 'speed') return n.speed_result?.status === 'pass'
    return true
  })

  if (detailNodeFilter.order === 'latency') {
    return [...list].sort((a, b) => {
      const la = a.latency_ms ?? 1e9
      const lb = b.latency_ms ?? 1e9
      return la !== lb ? la - lb : a.name.localeCompare(b.name)
    })
  }
  if (detailNodeFilter.order === 'download') {
    return [...list].sort((a, b) => {
      const sa = a.speed_result?.status === 'pass' ? a.speed_result.speed_mbps : -1
      const sb = b.speed_result?.status === 'pass' ? b.speed_result.speed_mbps : -1
      return sa !== sb ? sb - sa : a.name.localeCompare(b.name)
    })
  }
  return list
})

function nodeReasonHint(r: ProbeResultView | undefined): string {
  if (!r) return ''
  if (r.status === 'pass') return r.exit_evidence || ''
  if (r.status === 'stale') return r.stale_reason || ''
  return r.reason_detail || r.reason_code || ''
}

function goSourceProbes(src: Source) {
  detailOpen.value = false
  router.push({ path: '/probes', query: { source_id: String(src.id) } })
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

const detailNodeColumns = [
  { title: '节点', key: 'node', width: 240 },
  { title: '连通性', key: 'base', width: 135 },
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
  { title: 'ChatGPT', key: 'gpt', width: 105 },
  { title: 'Gemini', key: 'gem', width: 105 },
  { title: '检测时间', key: 'checked', width: 115 },
]

function confirmToggle(src: Source) {
  Modal.confirm({
    title: src.paused ? `启用来源「${src.name}」？` : `停用来源「${src.name}」？`,
    content: src.paused
      ? '启用后该来源的节点将重新参与探测与实时订阅分发。'
      : '停用后该来源的节点会立即从实时订阅与中继端口中排除。',
    okText: '确认',
    cancelText: '取消',
    async onOk() {
      await api.toggleSource(src.id)
      message.success(src.paused ? '来源已启用' : '来源已停用，候选已更新')
      await load()
      if (detailOpen.value && detailSource.value?.id === src.id) {
        await openDetail(src.id, false)
      }
    },
  })
}

function confirmDelete(src: Source) {
  Modal.confirm({
    title: `删除来源「${src.name}」？`,
    content: '将永久删除该来源及其快照记录，仅属于该来源的孤立节点也会被清理。',
    okText: '确认删除',
    okType: 'danger',
    cancelText: '取消',
    async onOk() {
      await api.deleteSource(src.id)
      message.success('来源已删除')
      detailOpen.value = false
      await load()
    },
  })
}

function quotaPercent(s: Source): number | null {
  if (!s.total_bytes || s.total_bytes <= 0) return null
  const used = (s.upload_bytes || 0) + (s.download_bytes || 0)
  return Math.round((used / s.total_bytes) * 100)
}

const columns = [
  { title: '来源名称', key: 'name', width: 220 },
  { title: '类型 / 标签', key: 'meta', width: 170 },
  { title: '流量用量', key: 'quota', width: 220 },
  { title: '到期时间', key: 'due', width: 110 },
  { title: '有效节点', dataIndex: 'active_node_count', key: 'count', width: 95 },
  { title: '上次同步', key: 'synced', width: 130 },
  { title: '状态', key: 'status', width: 115 },
  { title: '操作', key: 'actions', width: 205, align: 'right' as const },
]

onMounted(load)
</script>

<template>
  <header class="ld-pagehead">
    <div>
      <h1>订阅来源</h1>
    </div>
    <a-space>
      <a-button @click="load">
        <template #icon><ReloadOutlined /></template>
        刷新
      </a-button>
      <a-button type="primary" @click="addOpen = true">
        <template #icon><PlusOutlined /></template>
        添加来源
      </a-button>
    </a-space>
  </header>

  <section class="ld-panel">
    <div class="ld-ph">
      <h2>来源列表</h2>
      <span class="ld-chip blue">{{ sources.length }} 个来源</span>
    </div>
    <a-table
      :loading="loading"
      :columns="columns"
      :data-source="sources"
      :pagination="{ pageSize: 20, showTotal: (t: number) => `共 ${t} 条` }"
      row-key="id"
      :scroll="{ x: 980 }"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'name'">
          <strong>{{ record.name }}</strong>
          <div class="ld-tiny">{{ record.masked_host }}</div>
        </template>

        <template v-else-if="column.key === 'meta'">
          <a-space :size="4" wrap>
            <a-tag>{{ record.type === 'url' ? '远程URL' : record.type === 'manual' ? '手动节点' : '本地文本' }}</a-tag>
            <a-tag v-if="record.speed_test_enabled" color="cyan">可测速</a-tag>
            <a-tag v-if="record.node_prefix" color="geekblue">前缀: {{ record.node_prefix }}</a-tag>
            <a-tag v-for="t in record.tags" :key="t" color="blue">{{ t }}</a-tag>
          </a-space>
        </template>

        <template v-else-if="column.key === 'quota'">
          <template v-if="quotaPercent(record) === null">
            <span class="ld-tiny">上游未提供</span>
          </template>
          <template v-else>
            <div :style="{ color: record.is_over_quota ? '#ac2638' : undefined, fontWeight: record.is_over_quota ? 700 : 500 }">
              {{ formatBytes((record.upload_bytes || 0) + (record.download_bytes || 0)) }} /
              {{ formatBytes(record.total_bytes) }}
              <span class="ld-tiny">({{ quotaPercent(record) }}%)</span>
            </div>
            <a-progress
              :percent="Math.min(100, quotaPercent(record) || 0)"
              :show-info="false"
              size="small"
              :stroke-color="
                record.is_over_quota
                  ? '#ac2638'
                  : (quotaPercent(record) || 0) >= 85
                    ? '#e19430'
                    : '#2352d3'
              "
            />
          </template>
        </template>

        <template v-else-if="column.key === 'due'">
          <span v-if="!record.expire_at" class="ld-tiny">未知</span>
          <span v-else :style="{ color: record.is_expired ? '#ac2638' : undefined, fontWeight: 600 }">
            {{ record.is_expired ? '已过期' : `${daysUntil(record.expire_at)} 天` }}
          </span>
        </template>

        <template v-else-if="column.key === 'synced'">
          <span class="ld-tiny">{{ formatDateTime(record.last_synced_at) }}</span>
        </template>

        <template v-else-if="column.key === 'status'">
          <span v-if="syncingIds.has(record.id)" class="ld-chip blue">同步中…</span>
          <StatusChip v-else :status="record.paused ? 'paused' : record.status" />
          <div v-if="record.status === 'error' && record.last_error" class="ld-tiny" style="color: #ac2638; max-width: 150px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap" :title="record.last_error">
            {{ record.last_error }}
          </div>
        </template>

        <template v-else-if="column.key === 'actions'">
          <a-space :size="4">
            <a-button
              v-if="!record.paused"
              type="link"
              size="small"
              :loading="syncingIds.has(record.id)"
              @click="triggerSync(record)"
            >
              刷新
            </a-button>
            <a-button type="link" size="small" @click="openEdit(record)">编辑</a-button>
            <a-button type="link" size="small" @click="openDetail(record.id)">详情</a-button>
          </a-space>
        </template>
      </template>
    </a-table>
  </section>

  <!-- Add Source Modal -->
  <a-modal
    v-model:open="addOpen"
    title="添加订阅来源"
    ok-text="保存来源"
    cancel-text="取消"
    :confirm-loading="addLoading"
    :width="580"
    @ok="handleCreate"
  >
    <a-form layout="vertical" style="margin-top: 12px">
      <a-form-item label="来源类型">
        <a-segmented
          v-model:value="addForm.type"
          :options="[
            { label: '远程 URL 订阅', value: 'url' },
            { label: '导入配置文本', value: 'text' },
            { label: '手动录入节点', value: 'manual' },
          ]"
          block
        />
      </a-form-item>

      <a-row :gutter="12">
        <a-col :span="14">
          <a-form-item label="来源名称" required>
            <a-input v-model:value="addForm.name" placeholder="例如：主力机场 / 自建节点" :maxlength="60" />
          </a-form-item>
        </a-col>
        <a-col :span="10">
          <a-form-item label="解析器">
            <a-select v-model:value="addForm.parser">
              <a-select-option value="auto">自动识别 (URI / YAML / Surge)</a-select-option>
              <a-select-option value="uri">URI / Base64 列表</a-select-option>
              <a-select-option value="mihomo">受限 Mihomo YAML</a-select-option>
              <a-select-option value="surge">Surge [Proxy]</a-select-option>
            </a-select>
          </a-form-item>
        </a-col>
      </a-row>

      <a-form-item v-if="addForm.type === 'url'" label="订阅 URL" required>
        <a-input v-model:value="addForm.url" placeholder="https://example.com/sub?token=..." />
      </a-form-item>

      <a-form-item
        v-else
        :label="addForm.type === 'manual' ? '节点 URI 列表' : '订阅文本内容'"
        required
      >
        <a-textarea
          v-model:value="addForm.payload"
          :rows="6"
          placeholder="ss://...&#10;trojan://...&#10;或 proxies: YAML / Surge [Proxy] 片段"
          style="font-family: ui-monospace, Menlo, monospace; font-size: 12px"
        />
      </a-form-item>

      <a-form-item
        label="节点前缀"
        :extra="`预览：🇭🇰 ${addForm.node_prefix.trim() ? addForm.node_prefix.trim() + ' ' : ''}香港 01`"
      >
        <a-input v-model:value="addForm.node_prefix" placeholder="例如：【ASH10】" :maxlength="30" />
      </a-form-item>

      <a-row :gutter="12">
        <a-col :span="12">
          <a-form-item label="标签（逗号分隔）">
            <a-input v-model:value="addForm.tagsText" placeholder="主力, 亚太" />
          </a-form-item>
        </a-col>
        <a-col :span="12" v-if="addForm.type === 'url'">
          <a-form-item label="定时同步周期">
            <a-select v-model:value="addForm.interval_minutes">
              <a-select-option :value="360">每 6 小时</a-select-option>
              <a-select-option :value="720">每 12 小时</a-select-option>
              <a-select-option :value="1440">每 24 小时</a-select-option>
              <a-select-option :value="0">仅手动同步</a-select-option>
            </a-select>
          </a-form-item>
        </a-col>
      </a-row>

      <a-space direction="vertical" :size="8">
        <a-checkbox v-model:checked="addForm.speed_test_enabled">允许对该订阅的存活节点进行下载测速</a-checkbox>
        <a-checkbox v-model:checked="addForm.sync_now">保存后立即解析并同步快照</a-checkbox>
      </a-space>
    </a-form>
  </a-modal>

  <!-- Edit Source Modal -->
  <a-modal
    v-model:open="editOpen"
    title="编辑订阅来源"
    ok-text="保存修改"
    cancel-text="取消"
    :confirm-loading="editLoading"
    :width="580"
    @ok="handleEdit"
  >
    <a-form layout="vertical" style="margin-top: 12px">
      <a-row :gutter="12">
        <a-col :span="14">
          <a-form-item label="来源名称" required>
            <a-input v-model:value="editForm.name" placeholder="来源名称" :maxlength="60" />
          </a-form-item>
        </a-col>
        <a-col :span="10">
          <a-form-item label="解析器">
            <a-select v-model:value="editForm.parser">
              <a-select-option value="auto">自动识别 (URI / YAML / Surge)</a-select-option>
              <a-select-option value="uri">URI / Base64 列表</a-select-option>
              <a-select-option value="mihomo">受限 Mihomo YAML</a-select-option>
              <a-select-option value="surge">Surge [Proxy]</a-select-option>
            </a-select>
          </a-form-item>
        </a-col>
      </a-row>

      <a-form-item
        label="节点前缀"
        :extra="`预览：🇭🇰 ${editForm.node_prefix.trim() ? editForm.node_prefix.trim() + ' ' : ''}香港 01`"
      >
        <a-input v-model:value="editForm.node_prefix" placeholder="例如：【ASH10】" :maxlength="30" allow-clear />
      </a-form-item>

      <a-form-item
        v-if="editForm.type === 'url'"
        :label="`更换 URL（当前：${editForm.masked_host}，留空不变）`"
      >
        <a-input v-model:value="editForm.url" placeholder="留空则保持原地址" />
      </a-form-item>

      <a-form-item
        v-else
        label="替换文本内容（留空不变）"
      >
        <a-textarea
          v-model:value="editForm.payload"
          :rows="6"
          placeholder="仅在需要更新节点内容时粘贴新内容"
          style="font-family: ui-monospace, Menlo, monospace; font-size: 12px"
        />
      </a-form-item>

      <a-row :gutter="12">
        <a-col :span="12">
          <a-form-item label="标签（逗号分隔）">
            <a-input v-model:value="editForm.tagsText" placeholder="主力, 亚太" />
          </a-form-item>
        </a-col>
        <a-col :span="12" v-if="editForm.type === 'url'">
          <a-form-item label="定时同步周期">
            <a-select v-model:value="editForm.interval_minutes">
              <a-select-option :value="360">每 6 小时</a-select-option>
              <a-select-option :value="720">每 12 小时</a-select-option>
              <a-select-option :value="1440">每 24 小时</a-select-option>
              <a-select-option :value="0">仅手动同步</a-select-option>
            </a-select>
          </a-form-item>
        </a-col>
      </a-row>

      <a-space direction="vertical" :size="8">
        <a-checkbox v-model:checked="editForm.speed_test_enabled">允许对该订阅的存活节点进行下载测速</a-checkbox>
        <a-checkbox v-model:checked="editForm.sync_after_save">保存后立即重新同步</a-checkbox>
      </a-space>
    </a-form>
  </a-modal>

  <!-- Source Detail Modal (Metadata + Nodes Connectivity/Speed + Snapshot History) -->
  <a-modal
    v-model:open="detailOpen"
    :title="detailSource ? `订阅详情 · ${detailSource.name}` : '订阅详情'"
    :width="1020"
    :footer="null"
    centered
  >
    <a-spin :spinning="detailLoading">
      <template v-if="detailSource">
        <a-descriptions bordered size="small" :column="3" style="margin-top: 8px; margin-bottom: 14px">
          <a-descriptions-item label="来源主机" :span="2">{{ detailSource.masked_host }}</a-descriptions-item>
          <a-descriptions-item label="当前状态">
            <StatusChip :status="detailSource.paused ? 'paused' : detailSource.status" />
          </a-descriptions-item>
          <a-descriptions-item label="类型 / 解析器">
            {{ detailSource.type }} / {{ detailSource.parser }}
          </a-descriptions-item>
          <a-descriptions-item label="节点前缀">{{ detailSource.node_prefix || '未设置' }}</a-descriptions-item>
          <a-descriptions-item label="下载测速">
            <a-tag :color="detailSource.speed_test_enabled ? 'cyan' : 'default'">
              {{ detailSource.speed_test_enabled ? '已开启' : '未开启' }}
            </a-tag>
          </a-descriptions-item>
          <a-descriptions-item label="流量用量">
            <template v-if="quotaPercent(detailSource) !== null">
              {{ formatBytes((detailSource.upload_bytes || 0) + (detailSource.download_bytes || 0)) }} /
              {{ formatBytes(detailSource.total_bytes) }} ({{ quotaPercent(detailSource) }}%)
            </template>
            <span v-else class="ld-tiny">上游未提供</span>
          </a-descriptions-item>
          <a-descriptions-item label="最近同步">{{ formatDateTime(detailSource.last_synced_at) }}</a-descriptions-item>
          <a-descriptions-item label="有效节点">{{ detailSource.active_node_count }} 条</a-descriptions-item>
          <a-descriptions-item v-if="detailSource.last_error" label="最近错误" :span="3">
            <span style="color: #ac2638">{{ detailSource.last_error }}</span>
          </a-descriptions-item>
        </a-descriptions>

        <div style="display: flex; justify-content: space-between; align-items: center; gap: 10px; flex-wrap: wrap; margin-bottom: 12px">
          <a-space wrap>
            <a-button
              v-if="!detailSource.paused"
              type="primary"
              size="small"
              :loading="syncingIds.has(detailSource.id)"
              @click="triggerSync(detailSource)"
            >
              立即同步
            </a-button>
            <a-button size="small" @click="openEdit(detailSource)">
              <template #icon><EditOutlined /></template>
              编辑
            </a-button>
            <a-button size="small" @click="goSourceProbes(detailSource)">
              <template #icon><RadarChartOutlined /></template>
              去探测
            </a-button>
            <a-button size="small" @click="confirmToggle(detailSource)">
              {{ detailSource.paused ? '启用' : '停用' }}
            </a-button>
            <a-button danger size="small" @click="confirmDelete(detailSource)">
              <template #icon><DeleteOutlined /></template>
              删除
            </a-button>
          </a-space>

          <a-space :size="6" wrap>
            <span class="ld-chip green">通用可用 {{ detailNodeStats.basePass }} / {{ detailNodeStats.total }}</span>
            <span class="ld-chip blue">ChatGPT {{ detailNodeStats.gptPass }}</span>
            <span class="ld-chip blue">Gemini {{ detailNodeStats.gemPass }}</span>
            <span v-if="detailNodeStats.peakMBps > 0" class="ld-chip green">
              峰值 {{ detailNodeStats.peakMBps.toFixed(1) }} MB/s ({{ Math.round(detailNodeStats.peakMbps) }} Mbps)
            </span>
          </a-space>
        </div>

        <a-tabs v-model:activeKey="detailTab" size="small">
          <a-tab-pane key="nodes" :tab="`节点列表 (${detailNodes.length})`">
            <div style="display: flex; flex-wrap: wrap; gap: 8px; margin-bottom: 10px">
              <a-input
                v-model:value="detailNodeFilter.q"
                placeholder="搜索节点名称、原名、地区、协议…"
                allow-clear
                size="small"
                style="width: 240px"
              />
              <a-select v-model:value="detailNodeFilter.state" size="small" style="width: 125px">
                <a-select-option value="all">全部节点</a-select-option>
                <a-select-option value="pass">通用可用</a-select-option>
                <a-select-option value="fail">测活失败</a-select-option>
                <a-select-option value="unknown">未测 / 过期</a-select-option>
                <a-select-option value="speed">已有测速</a-select-option>
              </a-select>
              <a-select v-model:value="detailNodeFilter.order" size="small" style="width: 145px">
                <a-select-option value="default">默认顺序</a-select-option>
                <a-select-option value="latency">延迟从低到高</a-select-option>
                <a-select-option value="download">下载速率从高到低</a-select-option>
              </a-select>
            </div>

            <a-table
              :columns="detailNodeColumns"
              :data-source="filteredDetailNodes"
              :pagination="{ pageSize: 10, showSizeChanger: true, pageSizeOptions: ['10', '20', '50'], showTotal: (t: number) => `共 ${t} 条` }"
              row-key="id"
              size="small"
              :scroll="{ x: 880, y: 380 }"
            >
              <template #bodyCell="{ column, record }">
                <template v-if="column.key === 'node'">
                  <strong style="font-size: 13px">{{ record.name }}</strong>
                  <div v-if="record.original_name && record.original_name !== record.name" class="ld-tiny">
                    原名：{{ record.original_name }}
                  </div>
                  <div class="ld-tiny">{{ record.region }} · {{ record.protocol }}</div>
                </template>

                <template v-else-if="column.key === 'base'">
                  <StatusChip v-if="record.revoked" status="revoked" />
                  <StatusChip v-else-if="!record.enabled" status="paused" />
                  <template v-else>
                    <StatusChip :status="record.base_result.status" />
                    <div
                      v-if="nodeReasonHint(record.base_result)"
                      class="ld-tiny"
                      style="margin-top: 2px; max-width: 130px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap"
                      :title="nodeReasonHint(record.base_result)"
                    >
                      {{ nodeReasonHint(record.base_result) }}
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
                    <span class="ld-tiny" style="margin-left: 4px">
                      {{ record.speed_result.speed_mbps.toFixed(1) }} MB/s
                    </span>
                  </template>
                  <template v-else-if="record.speed_result && record.speed_result.status === 'fail'">
                    <StatusChip status="fail" />
                  </template>
                  <span v-else class="ld-tiny">—</span>
                </template>

                <template v-else-if="column.key === 'gpt'">
                  <StatusChip v-if="!record.enabled" :status="record.revoked ? 'revoked' : 'paused'" />
                  <StatusChip v-else :status="record.chatgpt_result.status" />
                </template>

                <template v-else-if="column.key === 'gem'">
                  <StatusChip v-if="!record.enabled" :status="record.revoked ? 'revoked' : 'paused'" />
                  <StatusChip v-else :status="record.gemini_result.status" />
                </template>

                <template v-else-if="column.key === 'checked'">
                  <span class="ld-tiny">{{ formatDateTime(record.last_checked_at) }}</span>
                </template>
              </template>
            </a-table>
          </a-tab-pane>

          <a-tab-pane key="snapshots" :tab="`同步快照 (${detailSnapshots.length})`">
            <a-empty v-if="!detailSnapshots.length" description="暂无同步快照" />
            <div v-else style="max-height: 410px; overflow-y: auto; padding-top: 6px; padding-right: 6px">
              <a-timeline>
                <a-timeline-item
                  v-for="sn in detailSnapshots"
                  :key="sn.id"
                  :color="sn.success ? 'green' : 'red'"
                >
                  <div style="display: flex; justify-content: space-between; align-items: baseline">
                    <strong>{{ sn.success ? '同步成功' : '同步失败（保留旧快照）' }}</strong>
                    <span class="ld-tiny">{{ formatDateTime(sn.created_at) }}</span>
                  </div>
                  <div class="ld-tiny" v-if="sn.success">
                    原始 {{ sn.raw_count }} · 解析 {{ sn.parsed_count }} · 跳过 {{ sn.skipped_count }} · 有效 {{ sn.active_count }}（+{{ sn.added_count }} / -{{ sn.removed_count }} / ~{{ sn.changed_count }}）
                  </div>
                  <div class="ld-tiny" v-else style="color: #ac2638">
                    {{ sn.error_message }}
                  </div>
                </a-timeline-item>
              </a-timeline>
            </div>
          </a-tab-pane>
        </a-tabs>
      </template>
    </a-spin>
  </a-modal>
</template>
