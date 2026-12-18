<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute } from 'vue-router'
import zhCN from 'ant-design-vue/es/locale/zh_CN'
import { message } from 'ant-design-vue'
import {
  HomeOutlined,
  CloudServerOutlined,
  RadarChartOutlined,
  DeploymentUnitOutlined,
  SendOutlined,
  LockOutlined,
  LogoutOutlined,
} from '@ant-design/icons-vue'
import { api } from '@/api/client'

const route = useRoute()

const authEnabled = ref(false)
const authenticated = ref(true)
const loginPassword = ref('')
const loginLoading = ref(false)

const themeConfig = {
  token: {
    colorPrimary: '#2352d3',
    borderRadius: 8,
    colorBgLayout: '#f4f6fa',
    colorText: '#19283f',
    colorTextSecondary: '#52637b',
    colorBorderSecondary: '#dfe6f1',
  },
}

const navItems = [
  { to: '/', label: '工作总览', icon: HomeOutlined },
  { to: '/sources', label: '订阅来源', icon: CloudServerOutlined },
  { to: '/probes', label: '节点探测', icon: RadarChartOutlined },
  { to: '/relay', label: '节点中继', icon: DeploymentUnitOutlined },
  { to: '/publish', label: '订阅发布', icon: SendOutlined },
]

const currentTitle = computed(() => (route.meta?.title as string) || '工作总览')

async function loadBootstrap() {
  try {
    const auth = await api.authMe()
    authEnabled.value = auth.auth_enabled
    authenticated.value = auth.authenticated
  } catch {
    // Ignore transient boot error
  }
}

async function handleLogin() {
  if (!loginPassword.value.trim()) {
    message.warning('请输入管理员口令')
    return
  }
  loginLoading.value = true
  try {
    await api.authLogin(loginPassword.value)
    authenticated.value = true
    loginPassword.value = ''
    message.success('登录成功')
    await loadBootstrap()
  } catch (err: any) {
    message.error(err?.message || '登录失败')
  } finally {
    loginLoading.value = false
  }
}

async function handleLogout() {
  await api.authLogout()
  authenticated.value = false
  message.info('已退出登录')
}

onMounted(() => {
  loadBootstrap()
})
</script>

<template>
  <a-config-provider :locale="zhCN" :theme="themeConfig">
    <!-- Single-Admin Auth Gate (when LINKDECK_ADMIN_PASSWORD is configured) -->
    <div v-if="authEnabled && !authenticated" class="ld-auth-gate">
      <div class="ld-auth-card">
        <div class="ld-auth-brand">
          <span class="ld-mark">
            <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8">
              <path d="M4 8 12 4l8 4-8 4z M4 12l8 4 8-4 M4 16l8 4 8-4" />
            </svg>
          </span>
          <div>
            <h2>LinkDeck 管理台</h2>
            <p class="ld-tiny">单管理员私有工作区 · 请输入管理员口令</p>
          </div>
        </div>
        <form class="ant-form ant-form-vertical" @submit.prevent="handleLogin">
          <a-form-item label="管理员口令">
            <a-input-password
              v-model:value="loginPassword"
              size="large"
              placeholder="输入 LINKDECK_ADMIN_PASSWORD"
              autofocus
            >
              <template #prefix><LockOutlined /></template>
            </a-input-password>
          </a-form-item>
          <a-button type="primary" html-type="submit" size="large" block :loading="loginLoading">
            登录管理台
          </a-button>
        </form>
      </div>
    </div>

    <!-- Main Operations Shell -->
    <div v-else class="ld-layout">
      <aside class="ld-rail">
        <router-link to="/" class="ld-logo">
          <span class="ld-mark" aria-hidden="true">
            <svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8">
              <path d="M4 8 12 4l8 4-8 4z M4 12l8 4 8-4 M4 16l8 4 8-4" />
            </svg>
          </span>
          <div>
            <b>LinkDeck</b>
            <small>个人网络管理台</small>
          </div>
        </router-link>

        <nav class="ld-nav" aria-label="主导航">
          <router-link
            v-for="item in navItems"
            :key="item.to"
            :to="item.to"
            :class="{ active: route.path === item.to }"
          >
            <component :is="item.icon" />
            <span>{{ item.label }}</span>
          </router-link>
        </nav>
      </aside>

      <div class="ld-stage">
        <header class="ld-topbar">
          <div class="ld-crumb">
            <span>个人工作区</span> / <strong>{{ currentTitle }}</strong>
          </div>
          <div class="ld-topr">
            <a-button v-if="authEnabled" size="small" @click="handleLogout">
              <template #icon><LogoutOutlined /></template>
              退出
            </a-button>
            <span class="ld-avatar" title="管理员">LD</span>
          </div>
        </header>

        <main class="ld-shell">
          <router-view />
        </main>
      </div>
    </div>
  </a-config-provider>
</template>

<style scoped>
.ld-auth-gate {
  min-height: 100vh;
  display: grid;
  place-items: center;
  background: radial-gradient(ellipse at 70% 10%, #243f73, transparent 60%), #101b2f;
  padding: 20px;
}
.ld-auth-card {
  width: min(400px, 100%);
  background: #ffffff;
  border-radius: 16px;
  padding: 28px;
  box-shadow: 0 24px 60px rgba(0, 0, 0, 0.35);
}
.ld-auth-brand {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 22px;
}
.ld-auth-brand h2 {
  margin: 0;
  font-size: 20px;
}
.ld-auth-brand p {
  margin: 2px 0 0;
}
</style>
