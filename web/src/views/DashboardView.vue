<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { message } from 'ant-design-vue'
import {
  CloudServerOutlined,
  CheckCircleOutlined,
  ThunderboltOutlined,
  RocketOutlined,
} from '@ant-design/icons-vue'
import { api, daysUntil, formatBytes } from '@/api/client'
import StatusChip from '@/components/StatusChip.vue'
import type { ClientFormat, DashboardData, FeedScope, Source } from '@/types'

const router = useRouter()
const loading = ref(true)
const data = ref<DashboardData | null>(null)

async function load() {
  loading.value = true
  try {
    data.value = await api.getDashboard()
  } catch (err: any) {
    message.error(err?.message || '加载总览失败')
  } finally {
    loading.value = false
  }
}

function goProbe(work: string, target = 'base') {
  router.push({ path: '/probes', query: { work, target } })
}

function quotaPercent(s: Source): number | null {
  if (!s.total_bytes || s.total_bytes <= 0) return null
  const used = (s.upload_bytes || 0) + (s.download_bytes || 0)
  return Math.round((used / s.total_bytes) * 100)
}

function quotaText(s: Source): string {
  if (!s.total_bytes || s.total_bytes <= 0) return '上游未提供'
  const used = (s.upload_bytes || 0) + (s.download_bytes || 0)
  return `${formatBytes(used)} / ${formatBytes(s.total_bytes)}`
}

const sourceColumns = [
  { title: '来源', key: 'name', width: 220 },
  { title: '流量用量', key: 'quota', width: 220 },
  { title: '到期', key: 'due', width: 110 },
  { title: '有效节点', dataIndex: 'active_node_count', key: 'count', width: 100 },
  { title: '同步状态', key: 'status', width: 120 },
  { title: '', key: 'action', width: 90, align: 'right' as const },
]

const subscriptionScope = ref<FeedScope>('base')
const copying = ref('')
const subscriptionFormats: { value: ClientFormat; label: string }[] = [
  { value: 'surge', label: 'Surge' },
  { value: 'loon', label: 'Loon' },
  { value: 'sing-box', label: 'sing-box' },
  { value: 'mihomo', label: 'Mihomo' },
]

async function copySubscription(format: ClientFormat, relay: boolean) {
  const key = `${format}-${relay}`
  copying.value = key
  try {
    const [token, system] = await Promise.all([api.getGlobalToken(), api.getSystemInfo()])
    const origin = system.public_base_url?.trim().replace(/\/+$/, '') || window.location.origin
    const path = relay ? `relay/${format}/${subscriptionScope.value}` : `${format}/${subscriptionScope.value}`
    const value = `${origin}/s/${token.token}/${path}`
    if (navigator.clipboard && window.isSecureContext) {
      await navigator.clipboard.writeText(value)
    } else {
      const input = document.createElement('textarea')
      input.value = value
      input.style.position = 'fixed'
      input.style.left = '-9999px'
      document.body.appendChild(input)
      input.select()
      const copied = document.execCommand('copy')
      input.remove()
      if (!copied) throw new Error('复制失败，请检查浏览器剪贴板权限')
    }
    message.success('订阅链接已复制')
  } catch (err: any) {
    message.error(err?.message || '复制订阅链接失败')
  } finally {
    copying.value = ''
  }
}

onMounted(load)
</script>

<template>
  <a-spin :spinning="loading && !data">
    <section class="ld-overview">
      <div>
        <h1>订阅工作台</h1>

      </div>
      <div class="ld-seq" aria-label="流程">
        <div>
          <span>01 / SYNC</span>
          <strong>更新来源</strong>
        </div>
        <div>
          <span>02 / PROBE</span>
          <strong>验证节点</strong>
        </div>
        <div>
          <span>03 / SUB</span>
          <strong>实时订阅</strong>
        </div>
      </div>
    </section>

    <div v-if="data && data.total_sources === 0" class="ld-callout" style="display: flex; justify-content: space-between; align-items: center; gap: 12px">
      <span>暂无订阅来源</span>
      <a-button type="primary" size="small" @click="router.push('/sources')">添加来源</a-button>
    </div>

    <!-- 4 KPI Metric Cards -->
    <div class="ld-kpi-grid" v-if="data">
      <button type="button" class="ld-kpi-card" @click="router.push('/sources')">
        <div class="ld-kpi-label">
          <span>启用来源</span>
          <CloudServerOutlined style="color: #2352d3" />
        </div>
        <div class="ld-kpi-num">{{ data.enabled_sources }}</div>
        <div class="ld-tiny">{{ data.expiring_sources.length }} 个 7 天内到期</div>
      </button>

      <button type="button" class="ld-kpi-card" @click="goProbe('eligible', 'base')">
        <div class="ld-kpi-label">
          <span>通用可用</span>
          <CheckCircleOutlined style="color: #097154" />
        </div>
        <div class="ld-kpi-num">{{ data.base_pass }} / {{ data.enabled_nodes }}</div>
      </button>

      <button type="button" class="ld-kpi-card" @click="goProbe('eligible', 'gpt')">
        <div class="ld-kpi-label">
          <span>ChatGPT 可入组</span>
          <ThunderboltOutlined style="color: #2352d3" />
        </div>
        <div class="ld-kpi-num">{{ data.gpt_eligible }}</div>
      </button>

      <button type="button" class="ld-kpi-card" @click="goProbe('eligible', 'gem')">
        <div class="ld-kpi-label">
          <span>Gemini 可入组</span>
          <RocketOutlined style="color: #2352d3" />
        </div>
        <div class="ld-kpi-num">{{ data.gem_eligible }}</div>
      </button>
    </div>

    <section class="ld-panel" style="margin-bottom: 14px">
      <div class="ld-ph">
        <h2>复制订阅</h2>
        <a-select v-model:value="subscriptionScope" style="width: 140px" aria-label="订阅能力">
          <a-select-option value="base">通用可用</a-select-option>
          <a-select-option value="gpt">ChatGPT</a-select-option>
          <a-select-option value="gem">Gemini</a-select-option>
          <a-select-option value="ai">双解锁</a-select-option>
        </a-select>
      </div>
      <div class="ld-pbody">
        <div v-for="item in subscriptionFormats" :key="item.value" class="ld-actionrow">
          <strong>{{ item.label }}</strong>
          <a-space>
            <a-button size="small" :loading="copying === `${item.value}-false`" :disabled="!!copying" @click="copySubscription(item.value, false)">复制直连</a-button>
            <a-button size="small" :loading="copying === `${item.value}-true`" :disabled="!!copying" @click="copySubscription(item.value, true)">复制中继</a-button>
          </a-space>
        </div>
      </div>
    </section>

    <!-- Sources Quota Table -->
    <section class="ld-panel" v-if="data">
      <div class="ld-ph">
        <h2>来源用量</h2>
        <a-space :size="8">
          <span class="ld-chip">{{ data.sources.length }} 个来源</span>
          <a-button type="link" size="small" @click="router.push('/sources')">所有来源 →</a-button>
        </a-space>
      </div>
      <a-table
        :columns="sourceColumns"
        :data-source="data.sources"
        :pagination="{ pageSize: 20, showTotal: (t: number) => `共 ${t} 条` }"
        row-key="id"
        size="middle"
        :scroll="{ x: 760 }"
      >
        <template #bodyCell="{ column, record }">
          <template v-if="column.key === 'name'">
            <strong>{{ record.name }}</strong>
            <div class="ld-tiny">{{ record.masked_host }}</div>
          </template>
          <template v-else-if="column.key === 'quota'">
            <template v-if="quotaPercent(record) === null">
              <span class="ld-tiny">上游未提供</span>
            </template>
            <template v-else>
              <div :style="{ color: record.is_over_quota ? '#ac2638' : undefined, fontWeight: record.is_over_quota ? 700 : 500 }">
                {{ quotaText(record) }}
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
            <span
              v-else
              :style="{
                color:
                  record.is_expired || (daysUntil(record.expire_at) || 99) <= 7
                    ? '#ac2638'
                    : undefined,
                fontWeight: 600,
              }"
            >
              {{ record.is_expired ? '已过期' : `${daysUntil(record.expire_at)} 天` }}
            </span>
          </template>
          <template v-else-if="column.key === 'status'">
            <StatusChip :status="record.paused ? 'paused' : record.status" />
          </template>
          <template v-else-if="column.key === 'action'">
            <a-button type="link" size="small" @click="router.push('/sources')">管理</a-button>
          </template>
        </template>
      </a-table>
    </section>
  </a-spin>
</template>
