<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{
  status: string
  label?: string
}>()

const map: Record<string, { text: string; cls: string }> = {
  pass: { text: '通过', cls: 'ok' },
  fail: { text: '失败', cls: 'bad' },
  stale: { text: '过期', cls: 'warn' },
  unknown: { text: '未知', cls: '' },
  synced: { text: '已同步', cls: 'ok' },
  low_quota: { text: '余额偏低', cls: 'warn' },
  error: { text: '同步错误', cls: 'bad' },
  pending: { text: '待同步', cls: '' },
  paused: { text: '已停用', cls: '' },
  revoked: { text: '已撤销', cls: 'bad' },
  included: { text: '纳入', cls: 'ok' },
  excluded: { text: '排除', cls: 'warn' },
}

const info = computed(() => map[props.status] || { text: props.status, cls: '' })
</script>

<template>
  <span :class="['ld-chip', info.cls]">{{ label || info.text }}</span>
</template>
