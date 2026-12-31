<script setup>
// Settings > General: which versions run here, and Sambly's own update.
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useToast } from '../toast'
import { useConfirm } from '../confirm'
import { useSettings } from '../settings'
import { sambaStatus } from '../samba'
import { once } from '../busy'
import Toggle from './Toggle.vue'

defineProps({ checkDaily: { type: Boolean, required: true } })
defineEmits(['toggle'])

const { t } = useI18n()
const { show: toast } = useToast()
const { show: confirmShow } = useConfirm()
const { formatDate } = useSettings()

const u = ref(null)
const waiting = ref('') // the version being installed
let timer = null
onMounted(async () => {
  try {
    u.value = await api.get('/api/v1/update')
    if (u.value.installing) follow(u.value.installing)
  } catch (e) { /* the card shows the versions it has */ }
})
onUnmounted(() => clearTimeout(timer))

const name = computed(() => 'Sambly ' + (sambaStatus.sambly_version || '').replace(/^(?=\d)/, 'v'))
const failure = computed(() => {
  const s = u.value
  if (!s) return ''
  if (s.install_error) return t('settings.update_error_' + s.install_error)
  // Until there is another release to try.
  if (s.last && !s.last.ok && s.last.from === s.version && (!s.latest || s.latest === s.last.to)) return t('settings.update_rolled_back', { to: 'v' + s.last.to, from: 'v' + s.last.from })
  return s.check_error && s.available ? t('settings.update_error_' + s.check_error) : ''
})
const line = computed(() => {
  const s = u.value
  if (!s) return ''
  if (waiting.value) return t('settings.update_installing', { version: 'v' + waiting.value })
  if (s.unsupported) return t('settings.update_unsupported_' + s.unsupported)
  if (s.check_error && !s.available) {
    return [t('settings.update_error_' + s.check_error), s.checked_at && t('settings.update_checked_ok', { when: formatDate(s.checked_at) })].filter(Boolean).join(' ')
  }
  return s.checked_at ? t('settings.update_checked', { when: formatDate(s.checked_at) }) : t('settings.update_not_checked')
})
// The badge beside the version: how it stands, at a glance.
const state = computed(() => {
  const s = u.value
  if (!s || s.unsupported) return null
  if (waiting.value) return { tone: 'busy', icon: 'loader-circle', text: t('settings.update_busy') }
  if (check.busy.value) return { tone: 'busy', icon: 'loader-circle', text: t('settings.update_checking') }
  if (s.available) return { tone: 'new', icon: 'arrow-up', text: t('settings.update_available', { version: 'v' + s.latest }) }
  if (s.check_error) return { tone: 'warn', icon: 'triangle-alert', text: t('settings.update_check_failed') }
  return s.checked_at ? { tone: 'ok', icon: 'check', text: t('settings.update_current') } : null
})

const check = once(async () => {
  try {
    // Mostly answered at once: long enough to see that something happened.
    const [res] = await Promise.all([api.post('/api/v1/update/check'), new Promise((ok) => setTimeout(ok, 700))])
    u.value = res
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
})

function install() {
  const version = u.value.latest
  confirmShow({
    title: t('settings.update_confirm_title', { version: 'v' + version }),
    body: t('settings.update_confirm_body'),
    actionLabel: t('settings.update_install'),
    icon: 'rotate-cw',
    onConfirm: async () => {
      try {
        u.value = await api.post('/api/v1/update/install', { version })
        follow(version)
      } catch (err) {
        toast(t('common.error_title'), err.message, 'err')
      }
    },
  })
}

// Sambly answers until it restarts, is gone for a moment, and comes back as
// the new version -- or as the old one, with the reason.
function follow(version) {
  waiting.value = version
  const until = Date.now() + 15 * 60000
  const ask = async () => {
    let s = null
    try { s = await api.get('/api/v1/update') } catch (e) { /* restarting */ }
    if (s) {
      if (s.version === version && !s.installing) { location.reload(); return }
      if (!s.installing) { u.value = s; waiting.value = ''; return }
    }
    if (Date.now() < until) timer = setTimeout(ask, 1500)
    else waiting.value = ''
  }
  timer = setTimeout(ask, 1500)
}
</script>

<template>
  <div class="card">
    <div class="settings-group-head">
      <div class="settings-group-title">{{ t('settings.about_title') }}</div>
    </div>
    <div class="settings-group-body">
      <div class="settings-item-row">
        <div style="flex:1;min-width:0">
          <div class="about-version">
            <span class="settings-item-label">{{ name }}</span>
            <span aria-live="polite">
              <span v-if="state" class="about-badge" :class="'about-badge-' + state.tone"><Icon :name="state.icon" :size="12" bold :class="{ spin: state.tone === 'busy' }" />{{ state.text }}</span>
            </span>
          </div>
          <div class="settings-item-body">
            <template v-if="u && u.available && !waiting"><a :href="u.notes_url" target="_blank" rel="noopener noreferrer" class="about-notes">{{ t('settings.update_notes') }}</a> · </template>{{ line }}
          </div>
          <div v-if="failure && !waiting" class="settings-item-body about-failure">{{ failure }}</div>
        </div>
        <template v-if="u && !u.unsupported">
          <button v-if="u.available || waiting" type="button" class="btn-primary" :disabled="!!waiting" @click="install">
            <Icon v-if="waiting" name="loader-circle" :size="16" class="spin" />
            {{ waiting ? t('settings.update_busy') : t('settings.update_button', { version: 'v' + u.latest }) }}
          </button>
          <button v-else type="button" class="settings-action-btn" :disabled="check.busy.value" @click="check">{{ t('settings.update_check_now') }}</button>
        </template>
      </div>
      <div class="settings-item-row">
        <div class="settings-item-label" style="flex:1;min-width:0">Samba</div>
        <span class="about-value">{{ sambaStatus.version || '—' }}</span>
      </div>
      <div class="settings-item-row">
        <div class="settings-item-label" style="flex:1;min-width:0">{{ t('settings.about_license') }}</div>
        <a href="https://github.com/buadamlaz/Sambly/blob/main/LICENSE" target="_blank" rel="noopener noreferrer" class="about-link">PolyForm Shield 1.0.0</a>
      </div>
      <div v-if="u && !u.unsupported" class="settings-item-row">
        <div style="flex:1;min-width:0">
          <div class="settings-item-label">{{ t('settings.update_daily_label') }}</div>
          <div class="settings-item-body">{{ t('settings.update_daily_body') }}</div>
        </div>
        <Toggle :on="checkDaily" :label="t('settings.update_daily_label')" @click="$emit('toggle')" />
      </div>
    </div>
  </div>
</template>
