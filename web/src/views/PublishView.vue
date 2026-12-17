<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { message, Modal } from 'ant-design-vue'
import {
  CopyOutlined,
  ReloadOutlined,
  KeyOutlined,
  PlayCircleOutlined,
} from '@ant-design/icons-vue'
import { api } from '@/api/client'
import StatusChip from '@/components/StatusChip.vue'
import type { ClientFormat, FeedScope, NodeEligibility, PreviewResponse, RelayBindingView, RelayStatus } from '@/types'

const router = useRouter()

interface FeedRow {
  value: ClientFormat
  label: string
}

const feedRows: FeedRow[] = [
  { value: 'surge', label: 'Surge' },
  { value: 'loon', label: 'Loon' },
  { value: 'sing-box', label: 'sing-box' },
  { value: 'mihomo', label: 'Mihomo' },
]

const scopes: { value: FeedScope; label: string }[] = [
  { value: 'base', label: '通用可用' },
  { value: 'gpt', label: 'ChatGPT' },
  { value: 'gem', label: 'Gemini' },
  { value: 'ai', label: '双解锁' },
]

const selectedFormat = ref<ClientFormat>('surge')
const selectedScope = ref<FeedScope>('base')
const feedSort = ref<'default' | 'latency' | 'speed'>('default')

const loading = ref(false)
const rotatingToken = ref(false)
const startingRelay = ref(false)
const preview = ref<PreviewResponse | null>(null)
const relayStatus = ref<RelayStatus | null>(null)
const globalToken = ref('')
const publicBaseURL = ref('')
const codeExpanded = ref(false)
const showExcluded = ref(false)

const baseOrigin = computed(() => {
  const pub = publicBaseURL.value.trim().replace(/\/+$/, '')
  return pub || window.location.origin
})

const currentScopeLabel = computed(() => scopes.find((s) => s.value === selectedScope.value)?.label || '')
const currentFormatLabel = computed(() => feedRows.find((f) => f.value === selectedFormat.value)?.label || '')

const bindingByNodeId = computed(() => {
  const m = new Map<string, RelayBindingView>()
  for (const b of relayStatus.value?.bindings || []) {
    m.set(b.node_id, b)
  }
  return m
})

const activeRelayBindings = computed(() => (relayStatus.value?.bindings || []).filter((b) => b.active))

const relayScopeCounts = computed<Record<FeedScope, number>>(() => {
  const list = activeRelayBindings.value
  let gpt = 0
  let gem = 0
  let ai = 0
  for (const b of list) {
    const g = b.gpt_status === 'pass'
    const m = b.gem_status === 'pass'
    if (g) gpt++
    if (m) gem++
    if (g && m) ai++
  }
  return { base: list.length, gpt, gem, ai }
})

function directCellCount(fmt: ClientFormat, sc: FeedScope): number {
  return preview.value?.counts[fmt]?.[sc] || 0
}

function buildURL(kind: 'direct' | 'relay', fmt: ClientFormat, sc: FeedScope): string {
  const base = baseOrigin.value
  const tok = globalToken.value || '<token>'
  const qs = feedSort.value === 'default' ? '' : `?sort=${feedSort.value}`
  if (kind === 'relay') {
    return `${base}/s/${tok}/relay/${fmt}/${sc}${qs}`
  }
  return `${base}/s/${tok}/${fmt}/${sc}${qs}`
}

function copySub(kind: 'direct' | 'relay', row: FeedRow) {
  if (!globalToken.value) {
    message.warning('正在获取全局订阅令牌，请稍后重试')
    return
  }
  if (kind === 'relay' && !relayStatus.value?.running) {
    message.warning('节点中继尚未启动，请先启动中继')
    return
  }
  const url = buildURL(kind, row.value, selectedScope.value)
  const tag = kind === 'relay' ? '中继' : '直连'
  void copyText(url, ` ${row.label} ${tag}·${currentScopeLabel.value}订阅`)
}

interface UnifiedNodeRow extends NodeEligibility {
  relay?: RelayBindingView
}

const unifiedNodes = computed<UnifiedNodeRow[]>(() => {
  const elig = preview.value?.eligibility || []
  const map = bindingByNodeId.value
  const rows: UnifiedNodeRow[] = elig.map((e) => ({
    ...e,
    relay: map.get(e.node_id),
  }))

  // Put included nodes first, then apply requested sort
  return rows.sort((a, b) => {
    if (a.included !== b.included) return a.included ? -1 : 1
    if (feedSort.value === 'latency') {
      const la = a.relay?.latency_ms ?? 1e9
      const lb = b.relay?.latency_ms ?? 1e9
      if (la !== lb) return la - lb
    } else if (feedSort.value === 'speed') {
      const sa = a.relay?.speed_result?.status === 'pass' ? a.relay.speed_result.speed_mbps : -1
      const sb = b.relay?.speed_result?.status === 'pass' ? b.relay.speed_result.speed_mbps : -1
      if (sa !== sb) return sb - sa
    }
    const pa = a.relay?.port ?? 1e9
    const pb = b.relay?.port ?? 1e9
    if (pa !== pb) return pa - pb
    return a.name.localeCompare(b.name)
  })
})

const displayedNodes = computed<UnifiedNodeRow[]>(() => {
  if (showExcluded.value) return unifiedNodes.value
  return unifiedNodes.value.filter((n) => n.included)
})

const includedCount = computed(() => unifiedNodes.value.filter((n) => n.included).length)
const activeMappedCount = computed(() => unifiedNodes.value.filter((n) => n.included && n.relay?.active).length)

const unifiedNodeColumns = [
  { title: '直连节点', key: 'name', width: 245 },
  { title: '中继端口映射', key: 'relay_port', width: 135 },
  { title: '中继代理地址', key: 'relay_addr', width: 255 },
  { title: '延迟 / 下载速率', key: 'perf', width: 170 },
  { title: '入组状态', key: 'status', width: 175 },
]

async function loadPreview() {
  loading.value = true
  try {
    preview.value = await api.previewFeed(selectedFormat.value, selectedScope.value, true)
  } catch (err: any) {
    message.error(err?.message || '加载实时订阅节点失败')
  } finally {
    loading.value = false
  }
}

async function loadMeta() {
  try {
    const [tokRes, rSt, sys] = await Promise.all([
      api.getGlobalToken(),
      api.getRelayStatus(),
      api.getSystemInfo(),
    ])
    globalToken.value = tokRes.token
    relayStatus.value = rSt
    publicBaseURL.value = sys.public_base_url || ''
  } catch {
    // ignore
  }
}

async function refreshAll() {
  await Promise.all([loadPreview(), loadMeta()])
}

function selectCell(row: FeedRow, sc: FeedScope) {
  selectedScope.value = sc
  selectedFormat.value = row.value
  loadPreview()
}

watch(selectedScope, () => {
  loadPreview()
})

async function handleStartRelay() {
  startingRelay.value = true
  try {
    relayStatus.value = await api.startRelay()
    message.success(`节点中继已启动，监听 ${relayStatus.value.active_ports} 个端口`)
  } catch (err: any) {
    message.error(err?.message || '启动中继失败')
  } finally {
    startingRelay.value = false
  }
}

function confirmRotateGlobalToken() {
  Modal.confirm({
    title: '重置全局订阅令牌？',
    content: '重置后旧订阅链接将立即失效，所有客户端需重新复制新链接。',
    okText: '确认重置',
    okType: 'danger',
    cancelText: '取消',
    async onOk() {
      rotatingToken.value = true
      try {
        const res = await api.rotateGlobalToken()
        globalToken.value = res.token
        message.success('全局订阅令牌已重置')
      } catch (err: any) {
        message.error(err?.message || '重置令牌失败')
      } finally {
        rotatingToken.value = false
      }
    },
  })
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

function copyRelayCurrentList(kind: 'socks5' | 'http') {
  const list = unifiedNodes.value.filter((n) => n.included && n.relay?.active).map((n) => n.relay!)
  if (!list.length) {
    message.warning('当前维度下暂无监听中的中继端口')
    return
  }
  const lines = list.map((b) => {
    const addr = kind === 'http' ? b.http_proxy_addr : b.proxy_addr
    return `${addr}#${encodeURIComponent(b.name)}`
  })
  void copyText(lines.join('\n'), ` ${list.length} 条 ${kind.toUpperCase()} 节点`)
}

onMounted(() => {
  refreshAll()
})
</script>

<template>
  <header class="ld-pagehead">
    <div style="display: flex; align-items: center; gap: 12px; flex-wrap: wrap">
      <h1 style="margin: 0">订阅发布</h1>
      <span class="ld-chip green">实时同步最新测活</span>
      <span v-if="relayStatus?.running" class="ld-chip blue">
        中继运行中 · {{ relayStatus.active_ports }} 端口
      </span>
      <span v-else class="ld-chip">中继未启动</span>
    </div>

    <a-space wrap>
      <a-button
        v-if="relayStatus && !relayStatus.running"
        type="primary"
        :loading="startingRelay"
        :disabled="!relayStatus.mihomo_available"
        @click="handleStartRelay"
      >
        <template #icon><PlayCircleOutlined /></template>
        启动中继
      </a-button>
      <a-button @click="refreshAll" :loading="loading">
        <template #icon><ReloadOutlined /></template>
        刷新
      </a-button>
      <a-button :loading="rotatingToken" @click="confirmRotateGlobalToken">
        <template #icon><KeyOutlined /></template>
        重置令牌
      </a-button>
    </a-space>
  </header>

  <!-- Unified Subscription Table (Direct + Relay in ONE list) -->
  <section class="ld-panel" style="margin-bottom: 14px">
    <div class="ld-ph">
      <h2>订阅</h2>
      <a-space wrap :size="8">
        <a-segmented
          v-model:value="selectedScope"
          size="small"
          :options="scopes"
        />
        <a-select v-model:value="feedSort" size="small" style="width: 118px">
          <a-select-option value="default">默认排序</a-select-option>
          <a-select-option value="latency">按延迟升序</a-select-option>
          <a-select-option value="speed">按速率降序</a-select-option>
        </a-select>
      </a-space>
    </div>

    <div class="ld-pbody" style="overflow-x: auto">
      <a-spin :spinning="loading && !preview">
        <table class="ld-matrix-table">
          <thead>
            <tr>
              <th style="width: 140px">客户端</th>
              <th v-for="sc in scopes" :key="sc.value">{{ sc.label }}</th>
              <th style="width: 220px; text-align: right">操作（{{ currentScopeLabel }}）</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="row in feedRows" :key="row.value">
              <td><strong>{{ row.label }}</strong></td>
              <td v-for="sc in scopes" :key="sc.value">
                <button
                  type="button"
                  class="ld-matrix-cell"
                  :class="{
                    active: selectedScope === sc.value && selectedFormat === row.value,
                    empty: directCellCount(row.value, sc.value) === 0,
                  }"
                  @click="selectCell(row, sc.value)"
                >
                  <span class="num">{{ directCellCount(row.value, sc.value) }}</span>
                  <span class="sub">
                    {{
                      relayStatus?.running
                        ? `中继 ${relayScopeCounts[sc.value] || 0}`
                        : '条节点'
                    }}
                  </span>
                </button>
              </td>
              <td style="text-align: right; white-space: nowrap">
                <a-space :size="6">
                  <a-button
                    type="primary"
                    ghost
                    size="small"
                    @click="copySub('direct', row)"
                  >
                    <template #icon><CopyOutlined /></template>
                    复制直连
                  </a-button>
                  <a-button
                    size="small"
                    :disabled="!relayStatus?.running"
                    @click="copySub('relay', row)"
                  >
                    <template #icon><CopyOutlined /></template>
                    复制中继
                  </a-button>
                </a-space>
              </td>
            </tr>
          </tbody>
        </table>
      </a-spin>
    </div>
  </section>

  <!-- Unified Direct <-> Relay Node Mapping List -->
  <section v-if="preview" class="ld-panel">
    <div class="ld-ph">
      <h2>节点与中继映射（{{ currentFormatLabel }} · {{ currentScopeLabel }}）</h2>
      <a-space :size="8" wrap>
        <span class="ld-chip green">已入组 {{ includedCount }} 条</span>
        <span class="ld-chip blue">中继监听 {{ activeMappedCount }}</span>
        <a-checkbox v-model:checked="showExcluded" style="font-size: 12px">
          显示未入组 ({{ unifiedNodes.length - includedCount }})
        </a-checkbox>
        <a-button size="small" :disabled="!activeMappedCount" @click="copyRelayCurrentList('socks5')">
          <template #icon><CopyOutlined /></template>
          复制 SOCKS5
        </a-button>
        <a-button
          v-if="relayStatus?.config.listener_type === 'mixed'"
          size="small"
          :disabled="!activeMappedCount"
          @click="copyRelayCurrentList('http')"
        >
          <template #icon><CopyOutlined /></template>
          复制 HTTP
        </a-button>
        <a-button size="small" @click="codeExpanded = !codeExpanded">
          {{ codeExpanded ? '收起预览' : '脱敏预览' }}
        </a-button>
        <a-button size="small" @click="router.push('/relay')">中继管理 →</a-button>
      </a-space>
    </div>

    <div v-if="codeExpanded" class="ld-pbody" style="padding-bottom: 0">
      <pre class="ld-codebox">{{ preview.masked_preview }}</pre>
    </div>

    <a-table
      :columns="unifiedNodeColumns"
      :data-source="displayedNodes"
      :pagination="{ pageSize: 15, showSizeChanger: true, pageSizeOptions: ['15', '30', '50', '100'], showTotal: (t: number) => `共 ${t} 条` }"
      row-key="node_id"
      size="small"
      :scroll="{ x: 960 }"
    >
      <template #bodyCell="{ column, record }">
        <template v-if="column.key === 'name'">
          <strong>{{ record.name }}</strong>
          <div v-if="record.original_name && record.original_name !== record.name" class="ld-tiny">
            原名：{{ record.original_name }}
          </div>
          <div class="ld-tiny">
            {{ record.source_names.join(' / ') }} · {{ record.region }} · {{ record.protocol }}
          </div>
        </template>

        <template v-else-if="column.key === 'relay_port'">
          <template v-if="record.relay">
            <a-tag
              :color="record.relay.active ? 'green' : 'default'"
              style="font-variant-numeric: tabular-nums; font-weight: 700"
            >
              :{{ record.relay.port }}
            </a-tag>
            <span class="ld-tiny">
              {{ record.relay.active ? '监听中' : record.relay.enabled ? '未启动' : '已关闭' }}
            </span>
          </template>
          <span v-else class="ld-tiny">—</span>
        </template>

        <template v-else-if="column.key === 'relay_addr'">
          <div v-if="record.relay" style="display: flex; align-items: center; gap: 6px">
            <code style="font-size: 12px">{{ record.relay.proxy_addr }}</code>
            <a-button
              type="link"
              size="small"
              style="padding: 0 4px"
              @click="copyText(record.relay.proxy_addr, 'SOCKS5 地址')"
            >
              SOCKS5
            </a-button>
            <a-button
              v-if="relayStatus?.config.listener_type === 'mixed'"
              type="link"
              size="small"
              style="padding: 0 4px"
              @click="copyText(record.relay.http_proxy_addr, 'HTTP 地址')"
            >
              HTTP
            </a-button>
          </div>
          <span v-else class="ld-tiny">—</span>
        </template>

        <template v-else-if="column.key === 'perf'">
          <div v-if="record.relay" style="font-variant-numeric: tabular-nums">
            <span style="font-weight: 600">
              {{ record.relay.latency_ms !== null ? `${record.relay.latency_ms} ms` : '—' }}
            </span>
            <template v-if="record.relay.speed_result && record.relay.speed_result.status === 'pass'">
              <span style="margin: 0 4px; color: #c4cedc">·</span>
              <strong style="color: #097154">
                {{ record.relay.speed_result.speed_mbps.toFixed(1) }} MB/s
              </strong>
              <span class="ld-tiny">({{ Math.round(record.relay.speed_result.speed_megabits) }} Mbps)</span>
            </template>
          </div>
          <span v-else class="ld-tiny">—</span>
        </template>

        <template v-else-if="column.key === 'status'">
          <StatusChip :status="record.included ? 'pass' : 'fail'" />
          <div v-if="!record.included && record.reason_text" class="ld-tiny" style="margin-top: 2px">
            {{ record.reason_text }}
          </div>
        </template>
      </template>
    </a-table>
  </section>
</template>

<style scoped>
.ld-matrix-table {
  width: 100%;
  border-collapse: collapse;
}
.ld-matrix-table th,
.ld-matrix-table td {
  padding: 8px 10px;
  border-bottom: 1px solid #e6ecf5;
  text-align: left;
}
.ld-matrix-table th {
  font-size: 12px;
  color: #52637b;
  font-weight: 600;
}
.ld-matrix-cell {
  width: 100%;
  padding: 9px 11px;
  border-radius: 8px;
  border: 1px solid #dfe6f1;
  background: #fafbfd;
  cursor: pointer;
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  transition: all 0.15s;
}
.ld-matrix-cell:hover {
  border-color: #2352d3;
  background: #f0f5ff;
}
.ld-matrix-cell.active {
  border-color: #2352d3;
  background: #e8f0ff;
  box-shadow: inset 0 0 0 1px #2352d3;
}
.ld-matrix-cell.empty .num {
  color: #ac2638;
}
.ld-matrix-cell .num {
  font-size: 17px;
  font-weight: 700;
  color: #19283f;
  font-variant-numeric: tabular-nums;
}
.ld-matrix-cell .sub {
  font-size: 11px;
  color: #6b7d95;
}
.ld-codebox {
  background: #101b2f;
  color: #dbe7ff;
  padding: 12px 14px;
  border-radius: 8px;
  font-size: 12px;
  max-height: 260px;
  overflow: auto;
  margin-bottom: 12px;
  font-family: ui-monospace, Menlo, monospace;
}
</style>
