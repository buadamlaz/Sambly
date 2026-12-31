<script setup>
import { onMounted, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api } from './api'
import { useI18n } from './i18n'
import './theme' // applies this browser's theme before the first paint
import { useSettings } from './settings'
import { auth } from './auth'
import LoginView from './views/LoginView.vue'
import SetupView from './views/SetupView.vue'
import AppShell from './components/AppShell.vue'
import ConfirmModal from './components/ConfirmModal.vue'
import ToastStack from './components/ToastStack.vue'
import ContextMenu from './components/ContextMenu.vue'

const { load: loadLocale, preferredLocale } = useI18n()
const { load: loadSettings, defaultLocale } = useSettings()
const router = useRouter()

// Before signing in the server only tells the language and date format.
watch(() => auth.view, (view, before) => { if (view === 'app' && before !== 'loading') loadSettings() })
watch(() => auth.relogin, (on) => { if (!on) loadSettings() })

onMounted(async () => {
  await loadSettings()
  // Text without a language file is keys, but a blank page is worse.
  await loadLocale(preferredLocale(defaultLocale.value)).catch(() => {})

  let setupComplete = true
  try {
    const status = await api.get('/api/v1/setup/status')
    setupComplete = status.setup_complete
    auth.setupCode = status.code_required
  } catch (e) {
    // If the status check itself fails, still try login rather than
    // showing a dead setup form for a transient error.
  }

  if (!setupComplete) {
    auth.view = 'setup'
    return
  }

  // /api/v1/auth/me always answers 200 with an "authenticated" flag
  // rather than a 401 when there's no session yet -- this boot-time
  // check runs on every page load before it's known whether one exists,
  // so "not logged in" is the expected common case here, not a request
  // failure (see the handler's own comment). The catch below still
  // covers a genuine failure (e.g. the server unreachable), falling back
  // to the same login view.
  try {
    const me = await api.get('/api/v1/auth/me')
    if (me.authenticated) {
      auth.username = me.username
      auth.role = me.role
      auth.locale = me.locale
      auth.view = 'app'
      // A bookmarked/refreshed deep link (e.g. /users) is left alone --
      // the router's own routes (including the catch-all redirect)
      // already resolved it to a real named route before this ever runs.
    } else {
      auth.view = 'login'
      if (router.currentRoute.value.path !== '/') router.replace('/')
    }
  } catch (e) {
    auth.view = 'login'
    if (router.currentRoute.value.path !== '/') router.replace('/')
  }
})
</script>

<template>
  <LoginView v-if="auth.view === 'login'" />
  <SetupView v-else-if="auth.view === 'setup'" />
  <AppShell v-else-if="auth.view === 'app'" />
  <ConfirmModal />
  <div v-if="auth.relogin" v-modal="null" class="relogin-overlay"><LoginView /></div>
  <ToastStack />
  <ContextMenu />
</template>
