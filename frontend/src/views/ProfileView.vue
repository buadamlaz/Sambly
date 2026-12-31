<script setup>
import { ref, reactive, computed, onMounted, onUnmounted } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useTheme, ACCENTS } from '../theme'
import { useLayout } from '../layout'
import { useSettings } from '../settings'
import { useToast } from '../toast'
import { auth } from '../auth'
import PasswordField from '../components/PasswordField.vue'
import Toggle from '../components/Toggle.vue'
import { confirmDiscard } from '../unsaved'
import { MIN_PASSWORD } from '../password'
import { useConfirm } from '../confirm'
import { once } from '../busy'
import { browserName } from '../browser'

const { t } = useI18n()
const router = useRouter()
const { mode: themeMode, setMode: setThemeMode, accent, setAccent } = useTheme()
const { collapsed, setCollapsed } = useLayout()
const { formatDate } = useSettings()
const { show: toast } = useToast()
const { show: confirmShow } = useConfirm()


// --- Session header -------------------------------------------------
const sessionIp = ref('')
const idleTimeoutMinutes = ref(0)
const sessionExpiresAt = ref(null)
const loadedAt = ref(Date.now())
const nowTick = ref(Date.now())
let tickTimer = null

onMounted(async () => {
  try {
    const me = await api.get('/api/v1/auth/me')
    if (me.authenticated) {
      sessionIp.value = me.ip || ''
      idleTimeoutMinutes.value = me.idle_timeout_minutes || 0
      sessionExpiresAt.value = me.session_expires_at ? new Date(me.session_expires_at) : null
      loadedAt.value = Date.now()
    }
  } catch (e) { /* header just shows blank meta if this fails */ }
  tickTimer = setInterval(() => { nowTick.value = Date.now() }, 30000)
  loadActivity()
})
onMounted(loadSessions)
onUnmounted(() => { if (tickTimer) clearInterval(tickTimer) })

const expiresInMinutes = computed(() => {
  void nowTick.value
  const idleRemainingMs = idleTimeoutMinutes.value * 60000 - (Date.now() - loadedAt.value)
  const absoluteRemainingMs = sessionExpiresAt.value ? sessionExpiresAt.value.getTime() - Date.now() : Infinity
  const remainingMs = Math.max(0, Math.min(idleRemainingMs, absoluteRemainingMs))
  return Math.max(1, Math.round(remainingMs / 60000))
})

const initials = computed(() => (auth.username || '?').slice(0, 2).toUpperCase())

// --- Console password -------------------------------------------------
const pw = reactive({ cur: '', nw: '', cf: '', err: null, busy: false })

const pwFields = computed(() => [
  { key: 'cur', label: t('profile.pw_current_label') },
  { key: 'nw', label: t('profile.pw_new_label') },
  { key: 'cf', label: t('profile.pw_confirm_label') },
])

// Mirrors the backend's own validPasswordStrength exactly (internal/
// httpserver/validate.go): MIN_PASSWORD characters, upper AND lower case, and at
// least one character that's neither a letter nor a digit -- kept in
// sync by hand since the two sides can't share Go code, but the rule
// itself is the same one enforced server-side, not a separate client
// guess at it.
const pwHasLength = computed(() => [...pw.nw].length >= MIN_PASSWORD)
const pwHasCase = computed(() => /[a-z]/.test(pw.nw) && /[A-Z]/.test(pw.nw))
const pwHasSpecial = computed(() => /[^A-Za-z0-9]/.test(pw.nw))
const pwMatches = computed(() => !!pw.nw && pw.nw === pw.cf)
const pwStrengthOk = computed(() => pwHasLength.value && pwHasCase.value && pwHasSpecial.value)

const pwRules = computed(() => [
  { key: 'length', ok: pwHasLength.value, label: t('profile.pw_rule_length') },
  { key: 'case', ok: pwHasCase.value, label: t('profile.pw_rule_case') },
  { key: 'special', ok: pwHasSpecial.value, label: t('profile.pw_rule_special') },
  { key: 'match', ok: pwMatches.value, label: t('profile.pw_rule_match') },
])

const pwReady = computed(() => !!pw.cur && pwStrengthOk.value && pwMatches.value && !pw.busy)

async function submitPassword() {
  if (!pw.cur) { pw.err = t('errors.validation_error'); return }
  if (!pwStrengthOk.value) { pw.err = t('errors.password_too_weak'); return }
  if (pw.nw === pw.cur) { pw.err = t('errors.password_unchanged'); return }
  if (!pwMatches.value) { pw.err = t('auth.error_password_mismatch'); return }

  pw.busy = true
  pw.err = null
  try {
    await api.post('/api/v1/account/password', { current_password: pw.cur, new_password: pw.nw })
    pw.cur = ''; pw.nw = ''; pw.cf = '';
    toast(t('profile.pw_success_title'), t('profile.pw_success_body'), 'ok')
  } catch (err) {
    pw.err = err.message
  } finally {
    pw.busy = false
  }
}

// --- Appearance ---------------------------------------------------
const themeOptions = [
  { id: 'light', swatch: '#F4F6FB', swatchBorder: '#E4E9F2', bar1: '#D6DEEC', bar2: '#00BBAB' },
  { id: 'dark', swatch: '#0F1117', swatchBorder: '#252B38', bar1: '#313847', bar2: '#00BBAB' },
  { id: 'system', swatch: 'linear-gradient(135deg,#F4F6FB 0 50%,#0F1117 50% 100%)', swatchBorder: '#C9D2E2', bar1: '#9AA6BC', bar2: '#00BBAB' },
]

const accentOptions = computed(() => ACCENTS.map((a) => ({ ...a, name: t('profile.accent_name_' + a.id) })))

// --- Open sessions --------------------------------------------------
// Loaded once and after a change, never on a timer: a request counts as
// activity and would keep this very session from timing out.
const sessions = ref([])
const sessionsFailed = ref(false)
async function loadSessions() {
  try {
    sessions.value = (await api.get('/api/v1/account/sessions')).sessions
    sessionsFailed.value = false
  } catch (e) { sessionsFailed.value = true }
}
const sessionRows = computed(() => sessions.value.map((s) => {
  const min = Math.floor(Math.max(0, nowTick.value - new Date(s.last_seen_at).getTime()) / 60000)
  const seen = s.current || min < 1 ? t('profile.sessions_now')
    : min < 60 ? t('profile.sessions_minutes_ago', { count: min }) : t('profile.sessions_hours_ago', { count: Math.floor(min / 60) })
  return { ...s, seen, name: browserName(s.user_agent) || t('profile.sessions_unknown_browser') }
}).sort((a, b) => b.current - a.current))
const closeSessions = once(async (path, done) => {
  try {
    await api.del('/api/v1/account/sessions' + path)
    toast(done, '', 'ok')
  } catch (err) {
    if (err.status !== 404) toast(t('common.error_title'), err.message, 'err')
  }
  await loadSessions()
})
function closeOthers() {
  confirmShow({
    title: t('profile.sessions_confirm_title'),
    body: t('profile.sessions_confirm_body'),
    actionLabel: t('profile.sessions_close_others'),
    color: 'var(--err)', soft: 'var(--err-soft)', icon: 'triangle-alert',
    dangerous: true,
    onConfirm: () => closeSessions('', t('profile.sessions_closed_others_toast')),
  })
}

// --- Recent activity ------------------------------------------------
const activity = ref([])
const activityLoaded = ref(false)
async function loadActivity() {
  try {
    const data = await api.get('/api/v1/audit/recent?limit=200')
    activity.value = (data.entries || []).filter((e) => e.actor === auth.username).slice(0, 6)
    activityLoaded.value = true
  } catch (e) { /* leave empty -- non-critical widget */ }
}
function activityColor(e) {
  return e.result === 'ok' ? 'var(--ok)' : 'var(--err)'
}
function goAudit() {
  router.push({ name: 'audit' })
}

// --- Sign out ---------------------------------------------------
async function signOut() {
  if (!(await confirmDiscard())) return
  try {
    await api.post('/api/v1/auth/logout')
  } catch (e) { /* session likely already gone server-side */ }
  api.clearCsrf()
  auth.view = 'login'
  router.replace('/')
}
</script>

<template>
  <div class="profile-page">
    <div class="card">
      <div class="profile-header">
        <div class="profile-avatar">{{ initials }}</div>
        <div style="flex:1;min-width:160px">
          <div class="profile-name">{{ auth.username }}</div>
          <div class="profile-role">{{ t('profile.role_admin') }}</div>
        </div>
        <div class="profile-header-meta">
          <div v-if="sessionIp" class="profile-meta-line">{{ t('profile.session_ip', { ip: sessionIp }) }}</div>
          <div v-if="idleTimeoutMinutes" class="profile-meta-line">{{ t('profile.session_expires', { minutes: expiresInMinutes }) }}</div>
        </div>
        <button type="button" class="btn-secondary btn-danger" @click="signOut">{{ t('profile.endsession_button') }}</button>
      </div>
    </div>

    <div class="profile-grid">
      <div class="profile-col">
        <div class="card">
          <div class="settings-group-head">
            <div class="settings-group-title">{{ t('profile.pw_card_title') }}</div>
            <div class="settings-group-sub">{{ t('profile.pw_card_sub') }}</div>
          </div>
          <div style="padding:16px;display:flex;flex-direction:column;gap:12px">
            <div class="profile-pw-grid">
              <label v-for="f in pwFields" :key="f.key" class="field">
                <span>{{ f.label }}</span>
                <PasswordField v-model="pw[f.key]" :autocomplete="f.key === 'cur' ? 'current-password' : 'new-password'" @update:model-value="pw.err = null" />
              </label>
            </div>

            <div class="profile-pw-rules">
              <div v-for="rule in pwRules" :key="rule.key" class="profile-pw-rule" :class="{ ok: rule.ok }">
                <Icon :name="rule.ok ? 'check' : 'minus'" :size="14" bold :stroke="rule.ok ? 'var(--ok)' : 'var(--text3)'" />
                <span>{{ rule.label }}</span>
              </div>
            </div>

            <div v-if="pw.err" class="form-error" role="alert" style="margin-top:0">
              <Icon name="circle-alert" :size="16" stroke="var(--err)" />
              <div>
                <div class="title">{{ t('common.error_title') }}</div>
                <div class="body">{{ pw.err }}</div>
              </div>
            </div>

            <div class="profile-pw-foot">
              <div class="profile-pw-note">{{ t('profile.pw_footer_note') }}</div>
              <button type="button" class="profile-pw-submit" :disabled="!pwReady" @click="submitPassword">
                {{ pw.busy ? t('profile.pw_submit_busy') : t('profile.pw_submit') }}
              </button>
            </div>
          </div>
        </div>

        <div class="card">
          <div class="settings-group-head">
            <div class="settings-group-title">{{ t('profile.appearance_card_title') }}</div>
            <div class="settings-group-sub">{{ t('profile.appearance_card_sub') }}</div>
          </div>
          <div style="padding:16px">
            <div class="settings-subhead">{{ t('settings.theme_label') }}</div>
            <div class="settings-theme-grid">
              <button
                v-for="th in themeOptions" :key="th.id" type="button"
                class="settings-theme-btn" :class="{ active: themeMode === th.id }" :aria-pressed="themeMode === th.id"
                @click="setThemeMode(th.id)"
              >
                <div class="settings-theme-swatch" :style="{ background: th.swatch, borderColor: th.swatchBorder }">
                  <span class="settings-theme-bar" :style="{ flex: 1, background: th.bar1 }"></span>
                  <span class="settings-theme-bar" :style="{ width: '22%', background: th.bar2 }"></span>
                </div>
                <span class="settings-theme-label">{{ t('settings.theme_' + th.id) }}</span>
              </button>
            </div>

            <div class="settings-subhead" style="margin-top:18px">{{ t('profile.accent_label') }}</div>
            <div class="profile-accent-row">
              <button
                v-for="a in accentOptions" :key="a.id" type="button"
                class="profile-accent-swatch" :class="{ active: accent === a.color }" :aria-pressed="accent === a.color" :aria-label="a.name"
                :style="{ background: a.color, borderColor: accent === a.color ? 'var(--text)' : 'transparent' }"
                :title="a.name" @click="setAccent(a.color)"
              >
                <Icon name="check" :size="16" bold v-if="accent === a.color" stroke="#fff" />
              </button>
            </div>
          </div>
          <div class="settings-group-body profile-sidebar-row">
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('profile.defaults_sidebar_label') }}</div>
                <div class="settings-item-body">{{ t('profile.defaults_sidebar_body') }}</div>
              </div>
              <Toggle :on="collapsed" :label="t('profile.defaults_sidebar_label')" @click="setCollapsed(!collapsed)" />
            </div>
          </div>
        </div>
      </div>

      <div class="profile-col">
        <div class="card">
          <div class="settings-group-head profile-sessions-head">
            <div style="flex:1;min-width:0">
              <div class="settings-group-title">{{ t('profile.sessions_card_title') }}</div>
              <div class="settings-group-sub">{{ t('profile.sessions_card_sub') }}</div>
            </div>
            <button v-if="sessions.length > 1" type="button" class="settings-action-btn settings-action-btn-danger" :disabled="closeSessions.busy.value" @click="closeOthers">{{ t('profile.sessions_close_others') }}</button>
          </div>
          <div v-if="sessionsFailed" class="ug-list-empty">{{ t('profile.sessions_failed') }}</div>
          <div v-for="s in sessionRows" v-else :key="s.id" class="profile-activity-row">
            <div style="flex:1;min-width:0">
              <div class="settings-item-label" :title="s.user_agent">{{ s.name }}</div>
              <div class="profile-session-meta">{{ s.ip }} · {{ s.seen }}</div>
            </div>
            <span v-if="s.current" class="ug-badge profile-session-current">{{ t('profile.sessions_current') }}</span>
            <button v-else type="button" class="settings-action-btn" :disabled="closeSessions.busy.value" :aria-label="t('profile.sessions_close') + ': ' + s.name + ', ' + s.ip" @click="closeSessions('/' + s.id, t('profile.sessions_closed_toast'))">{{ t('profile.sessions_close') }}</button>
          </div>
        </div>

        <div class="card">
          <div class="settings-group-head" style="border-bottom:1px solid var(--border)">
            <div class="settings-group-title">{{ t('profile.activity_card_title') }}</div>
          </div>
          <div v-if="activityLoaded && !activity.length" class="ug-list-empty">{{ t('profile.activity_empty') }}</div>
          <div v-for="(a, i) in activity" :key="a.timestamp + '-' + i" class="profile-activity-row">
            <span class="profile-activity-dot" :style="{ background: activityColor(a) }"></span>
            <div class="profile-activity-action">{{ a.action }}</div>
            <div class="profile-activity-target">{{ a.target && a.target !== auth.username ? a.target : '—' }}</div>
            <div class="profile-activity-ts">{{ formatDate(a.timestamp) }}</div>
          </div>
          <div v-if="activity.length" class="profile-activity-foot">
            <div class="profile-activity-foot-text">{{ t('profile.activity_count_label', { count: activity.length }) }}</div>
            <button type="button" class="profile-activity-link" @click="goAudit">{{ t('profile.activity_full_link') }}</button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
