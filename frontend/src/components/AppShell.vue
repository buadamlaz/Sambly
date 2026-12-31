<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { useRoute, useRouter, RouterView, RouterLink } from 'vue-router'
import { api } from '../api'
import { useI18n } from '../i18n'
import { auth } from '../auth'
import { sambaStatus, refreshSambaStatus, serviceStateLabel } from '../samba'
import { useLayout } from '../layout'
import { formatDuration } from '../format'
import { confirmDiscard } from '../unsaved'
import ThemeLocaleSwitch from './ThemeLocaleSwitch.vue'
import BrandLogo from './BrandLogo.vue'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()

const { collapsed, toggleCollapsed } = useLayout()

const userMenuOpen = ref(false)
function closeUserMenu(e) {
  if (!e.target.closest('.user-menu')) userMenuOpen.value = false
}
function onEscape(e) {
  if (e.key === 'Escape') userMenuOpen.value = false
}
onMounted(() => {
  document.addEventListener('click', closeUserMenu)
  document.addEventListener('keydown', onEscape)
})
onUnmounted(() => {
  document.removeEventListener('click', closeUserMenu)
  document.removeEventListener('keydown', onEscape)
})

function toggleUserMenu() {
  userMenuOpen.value = !userMenuOpen.value
}

const initials = computed(() => (auth.username || '?').slice(0, 2).toUpperCase())

const smbdState = computed(() => sambaStatus.services.smbd || null)
const smbdColor = computed(() => {
  const s = smbdState.value
  if (s === 'running') return 'var(--ok)'
  if (s === 'error') return 'var(--err)'
  return 'var(--text3)'
})

onMounted(() => {
  refreshSambaStatus().catch(() => { /* sidebar health is informational only */ })
})

async function signOut() {
  if (!(await confirmDiscard())) return
  try {
    await api.post('/api/v1/auth/logout')
  } catch (e) { /* session likely already gone server-side */ }
  api.clearCsrf()
  auth.view = 'login'
  router.replace('/')
}

const NAV = [
  { group: 'nav.group_overview', items: [
    { name: 'dashboard', label: 'nav.dashboard', icon: 'layout-dashboard' },
  ]},
  { group: 'nav.group_files_samba', items: [
    { name: 'files', label: 'nav.files', icon: 'folder-open' },
    { name: 'shares', label: 'nav.shares', icon: 'share-2' },
    { name: 'sessions', label: 'nav.sessions', icon: 'monitor-smartphone' },
    { name: 'openfiles', label: 'nav.openfiles', icon: 'file-lock' },
    { name: 'users', label: 'nav.users', icon: 'users' },
  ]},
  { group: 'nav.group_configuration', items: [
    { name: 'smbconf', label: 'nav.smbconf', icon: 'file-code', mono: true },
    { name: 'settings', label: 'nav.settings', icon: 'settings-2' },
  ]},
  { group: 'nav.group_system', items: [
    { name: 'logs', label: 'nav.logs', icon: 'logs' },
    { name: 'monitoring', label: 'nav.monitoring', icon: 'activity' },
    { name: 'audit', label: 'nav.audit', icon: 'shield-check' },
  ]},
]
</script>

<template>
  <div class="shell" :class="{ collapsed }">
    <aside class="sidebar">
      <div class="sidebar-head">
        <RouterLink :to="{ name: 'dashboard' }" class="sidebar-brand" :title="t('app.home_link')" :aria-label="t('app.home_link')">
          <BrandLogo variant="icon" class="sidebar-logo-icon" />
          <span class="sidebar-brand-label">
            <BrandLogo variant="word" class="sidebar-logo-word" />
            <span class="sidebar-brand-sub">
              <span class="sidebar-brand-host" :title="sambaStatus.server.hostname">{{ sambaStatus.server.hostname || '—' }}</span>
              <span v-if="sambaStatus.sambly_version" class="sidebar-brand-version">{{ sambaStatus.sambly_version.replace(/^(?=\d)/, 'v') }}</span>
            </span>
          </span>
        </RouterLink>
      </div>

      <nav class="sidebar-nav">
        <template v-for="group in NAV" :key="group.group">
          <div class="nav-group-label">{{ t(group.group) }}</div>
          <RouterLink v-for="item in group.items" :key="item.name" :to="{ name: item.name }" class="nav-item" active-class="active" :title="collapsed ? t(item.label) : null" :aria-label="t(item.label)">
            <Icon :name="item.icon" :size="18" />
            <span class="nav-label" :class="{ 'nav-label-mono': item.mono }">{{ t(item.label) }}</span>
          </RouterLink>
        </template>
      </nav>

      <div class="sidebar-foot">
        <div class="sidebar-health">
          <div class="sidebar-health-dot" :style="{ background: smbdColor }"></div>
          <div class="sidebar-health-text">
            <div class="sidebar-health-name">smbd {{ serviceStateLabel(smbdState, t) }}</div>
            <div class="sidebar-health-sub">{{ sambaStatus.server.uptime_seconds ? formatDuration(sambaStatus.server.uptime_seconds) : '—' }}</div>
          </div>
          <button type="button" class="icon-btn sidebar-toggle" :title="t(collapsed ? 'app.sidebar_expand' : 'app.sidebar_collapse')" @click="toggleCollapsed">
            <Icon :name="collapsed ? 'chevron-right' : 'chevron-left'" :size="14" />
          </button>
        </div>
      </div>
    </aside>

    <div class="shell-main">
      <header class="shell-header">
        <div class="header-titles">
          <div class="breadcrumb">{{ t(route.meta.section) }}</div>
          <h1 class="page-title">{{ t(route.meta.title) }}</h1>
        </div>
        <div style="flex:1"></div>
        <ThemeLocaleSwitch />
        <div class="user-menu">
          <button type="button" class="user-menu-trigger" :aria-expanded="userMenuOpen" :aria-label="auth.username" @click="toggleUserMenu">
            <div class="user-avatar">{{ initials }}</div>
            <div class="user-name-block">
              <div>{{ auth.username }}</div>
            </div>
          </button>
          <div v-if="userMenuOpen" class="user-menu-dropdown">
            <RouterLink :to="{ name: 'profile' }" class="user-menu-item" @click="userMenuOpen = false">{{ t('app.profile_appearance') }}</RouterLink>
            <RouterLink :to="{ name: 'settings' }" class="user-menu-item" @click="userMenuOpen = false">{{ t('nav.settings') }}</RouterLink>
            <button type="button" class="user-menu-item user-menu-danger" @click="signOut">{{ t('app.sign_out') }}</button>
          </div>
        </div>
      </header>

      <main class="shell-content">
        <RouterView />
      </main>
    </div>
  </div>
</template>
