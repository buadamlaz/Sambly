<script setup>
import { ref, computed, onMounted } from 'vue'
import { api } from '../api'
import { useI18n, LANGS } from '../i18n'
import { useRoute, useRouter } from 'vue-router'
import { once } from '../busy'
import { formatPercent } from '../format'
import { useSettings } from '../settings'
import { useToast } from '../toast'
import { useConfirm } from '../confirm'
import { useTheme, applySite, ACCENTS } from '../theme'
import { clearPrefs } from '../prefs'
import { useLayout } from '../layout'
import Toggle from '../components/Toggle.vue'
import AboutCard from '../components/AboutCard.vue'
import LoadState from '../components/LoadState.vue'
import NetworkAccess from '../components/NetworkAccess.vue'
import RestartNotice from '../components/RestartNotice.vue'
import SelfNotice from '../components/SelfNotice.vue'
import { self, useSelfRestart } from '../self'
import { sambaStatus, refreshSambaStatus, serviceStateLabel, nmbdOff } from '../samba'

const { t, load: loadLocale, hasOwnLocale } = useI18n()
const { ownMode, ownAccent } = useTheme()
const { resetCollapsed } = useLayout()
const { defaultLocale, dateFormat, defaultView, defaultShowHidden, defaultTheme, defaultAccent, raw, FORMATS, update } = useSettings()
const { show: toast } = useToast()
const { show: confirmShow } = useConfirm()

const tabs = computed(() => [
  { id: 'general', label: t('settings.tab_general') },
  { id: 'service', label: t('settings.tab_service') },
  { id: 'security', label: t('settings.tab_security') },
  { id: 'files', label: t('settings.tab_files') },
  { id: 'logging', label: t('settings.tab_logging') },
])
// In the address, so that a reload or a link opens the same tab.
const route = useRoute()
const router = useRouter()
const activeTab = computed({
  get: () => (tabs.value.some((x) => x.id === route.query.tab) ? route.query.tab : 'general'),
  set: (id) => router.replace({ query: id === 'general' ? {} : { tab: id } }),
})
const hiddenKey = /Mac|iPod|iPhone|iPad/.test(navigator.platform) ? '⌘H' : 'Ctrl+H'

// Each option previews itself against the current moment, so nobody has
// to guess what "dmy_24h" actually looks like -- mirrors the worked
// examples in the design's own settings item bodies (e.g. `workgroup = NOVA`).
const now = new Date()
const dateFormatOptions = computed(() => Object.keys(FORMATS).map((key) => ({ key, preview: FORMATS[key].fn(now) })))

async function onLocaleChange(e) {
  try {
    await update('default_locale', e.target.value)
    // Same rule as at start-up: a language picked in this browser wins.
    if (!hasOwnLocale()) await loadLocale(defaultLocale.value)
    toast(t('settings.saved_toast'), t(hasOwnLocale() ? 'settings.own_choice_stays' : 'settings.language_label'), 'ok')
  } catch (err) {
    redraw()
    toast(t('common.error_title'), err.message, 'err')
  }
}
// The site's theme and accent colour. Somebody who picked their own keeps it.
async function onSiteLook(key, value, own, labelKey) {
  if (value === raw.value[key]) return
  try {
    await update(key, value)
    toast(t('settings.saved_toast'), t(own() ? 'settings.own_choice_stays' : labelKey), 'ok')
  } catch (err) {
    redraw()
    toast(t('common.error_title'), err.message, 'err')
  }
}
async function onDateFormatChange(e) {
  try {
    await update('date_format', e.target.value)
    toast(t('settings.saved_toast'), t('settings.dateformat_label'), 'ok')
  } catch (err) {
    redraw()
    toast(t('common.error_title'), err.message, 'err')
  }
}

const onDefaultViewChange = once(async (v) => {
  if (v === defaultView.value) return
  try {
    await update('default_view', v)
    toast(t('settings.saved_toast'), t('settings.default_view_label'), 'ok')
  } catch (err) {
    redraw()
    toast(t('common.error_title'), err.message, 'err')
  }
})
const onShowHiddenToggle = once(async () => {
  const next = defaultShowHidden.value === 'true' ? 'false' : 'true'
  try {
    await update('show_hidden', next)
    toast(t('settings.saved_toast'), t('settings.show_hidden_label'), 'ok')
  } catch (err) {
    redraw()
    toast(t('common.error_title'), err.message, 'err')
  }
})

// Generic helpers for the many one-off settings rows below (Security's
// access-control group, Files & shares' share-defaults group) -- each is
// just "PUT one key, toast its own label" like the handlers above, so
// there's no reason to hand-write one function per row.
async function onSettingSelect(key, value, labelKey) {
  if (value === raw.value[key]) return
  try {
    await update(key, value)
    toast(t('settings.saved_toast'), t(labelKey), 'ok')
  } catch (err) {
    redraw()
    toast(t('common.error_title'), err.message, 'err')
  }
}
const onSettingToggle = once(async (key, labelKey) => {
  const next = raw.value[key] === 'false' ? 'true' : 'false'
  try {
    await update(key, next)
    toast(t('settings.saved_toast'), t(labelKey), 'ok')
  } catch (err) {
    redraw()
    toast(t('common.error_title'), err.message, 'err')
  }
})
// The server refused a value: show the stored one again.
function redraw() {
  raw.value = { ...raw.value }
}
async function onMaskInput(key, labelKey, e) {
  const value = e.target.value.trim()
  if (!/^[0-7]{3,4}$/.test(value)) {
    toast(t('common.error_title'), t('errors.invalid_mode'), 'err')
    e.target.value = raw.value[key]
    return
  }
  try {
    await update(key, value)
    toast(t('settings.saved_toast'), t(labelKey), 'ok')
  } catch (err) {
    redraw()
    toast(t('common.error_title'), err.message, 'err')
  }
}

// [global] smb.conf directives (Service/Security/Logging tabs) -- a
// separate load/save surface from the generic settings above, since it
// goes through samba.WriteShareConfig's testparm -> backup -> reload
// pipeline rather than a plain key/value write.
const globalConf = ref({})
const globalState = ref('loading')
async function loadGlobalConf() {
  try {
    globalConf.value = await api.get('/api/v1/samba/global')
    globalState.value = 'ready'
  } catch (e) {
    globalState.value = 'failed'
  }
}
// Resolves to whether it was saved.
async function updateGlobalConf(partial, labelKey) {
  try {
    globalConf.value = await api.put('/api/v1/samba/global', partial)
    toast(t('settings.global_saved_toast'), t(labelKey), 'ok')
    if (globalConf.value.reopen) toast(t(labelKey), t('shares.reopen_note'), 'info')
    refreshSambaStatus().catch(() => {}) // does it need a restart?
    return true
  } catch (err) {
    globalConf.value = { ...globalConf.value } // redraw: put the refused field back
    toast(t('common.error_title'), err.message, 'err')
    return false
  }
}
function onGlobalTextChange(key, labelKey, e) {
  updateGlobalConf({ [key]: e.target.value }, labelKey)
}
function onGlobalSelectChange(key, labelKey, e) {
  updateGlobalConf({ [key]: e.target.value }, labelKey)
}
// The values each [global] select offers. One written into smb.conf by hand
// that isn't among them is added as it is, or the box would look empty.
const GLOBAL_OPTIONS = {
  min_protocol: ['SMB2', 'SMB3_00', 'SMB3_11'],
  server_signing: ['mandatory'],
  smb_encrypt: ['off', 'desired', 'required'],
  log_level: ['0', '1', '2', '3'],
}
const PROTOCOL_LABELS = { SMB2: 'SMB 2.1', SMB3_00: 'SMB 3.0', SMB3_11: 'SMB 3.1.1' }
function globalOptions(key) {
  const own = globalConf.value[key]
  const list = GLOBAL_OPTIONS[key]
  return own && !list.includes(own) ? [...list, own] : list
}
const onGlobalToggle = once((key, labelKey) => updateGlobalConf({ [key]: !globalConf.value[key] }, labelKey))
function onMaxLogSizeChange(e) {
  const value = e.target.value.trim()
  if (value !== '' && !/^\d+$/.test(value)) {
    toast(t('common.error_title'), t('settings.log_maxsize_invalid'), 'err')
    e.target.value = globalConf.value.max_log_size || ''
    return
  }
  updateGlobalConf({ max_log_size: value }, 'settings.log_maxsize_label')
}

// Service tab: reload/restart reuse the exact same endpoint and
// safe/dangerous split Dashboard's own service card uses -- reload never
// disrupts an existing connection, restart and stop do.
function runServiceAction(service, action, labelKey) {
  const isSafe = action === 'reload' || action === 'start'
  const run = async () => {
    try {
      await api.post(`/api/v1/samba/services/${service}/${action}`)
      toast(t('dashboard.done_' + action, { service }), '', 'ok')
      refreshSambaStatus()
    } catch (err) {
      toast(t('common.error_title'), err.message, 'err')
    }
  }
  if (isSafe) {
    run()
    return
  }
  confirmShow({
    title: t('dashboard.confirm_' + action + '_title', { service }),
    body: t('settings.svc_confirm_body'),
    detail: `systemctl ${action} ${service}`,
    actionLabel: t(labelKey),
    color: 'var(--err)', soft: 'var(--err-soft)', icon: 'rotate-cw',
    dangerous: true,
    onConfirm: run,
  })
}
// NetBIOS is a line in smb.conf that smbd reads only when it starts, and
// the only reason for nmbd to run: the three are changed together.
const applyNetbios = once(async (on) => {
  if (!(await updateGlobalConf({ netbios: on }, 'settings.svc_netbios_label'))) return
  try {
    await api.post('/api/v1/samba/services/smbd/restart')
    await api.post(`/api/v1/samba/services/nmbd/${on ? 'start' : 'stop'}`)
    toast(t('dashboard.done_' + (on ? 'start' : 'stop'), { service: 'nmbd' }), '', 'ok')
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
  refreshSambaStatus().catch(() => {})
})
function toggleNetbios() {
  if (applyNetbios.busy.value) return
  const on = !globalConf.value.netbios
  confirmShow({
    title: t(on ? 'settings.svc_netbios_on_title' : 'settings.svc_netbios_off_title'),
    body: t('settings.svc_netbios_confirm_body'),
    detail: `disable netbios = ${on ? 'no' : 'yes'}\nsystemctl restart smbd\nsystemctl ${on ? 'start' : 'stop'} nmbd`,
    actionLabel: t(on ? 'settings.svc_netbios_on_action' : 'settings.svc_netbios_off_action'),
    color: 'var(--err)', soft: 'var(--err-soft)', icon: 'rotate-cw',
    dangerous: true,
    onConfirm: () => applyNetbios(on),
  })
}

// "Start on boot" is one shared toggle for both monitored services --
// matching the design's own single control -- reflecting on only when
// both are actually enabled, so a genuinely mixed state (one enabled,
// one not, set by hand outside Sambly) reads as "off" rather than
// silently claiming a state that isn't fully true.
const restartSelf = useSelfRestart()
const autostartOn = computed(() => !!(sambaStatus.enabled && sambaStatus.enabled.smbd && sambaStatus.enabled.nmbd))
const toggleAutostart = once(async () => {
  const action = autostartOn.value ? 'disable' : 'enable'
  try {
    await Promise.all(['smbd', 'nmbd'].map((svc) => api.post(`/api/v1/samba/services/${svc}/${action}`)))
    toast(t('settings.saved_toast'), t('settings.svc_autostart_label'), 'ok')
    refreshSambaStatus()
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
})

const createBackupNow = once(async () => {
  try {
    const res = await api.post('/api/v1/samba/conf/backups')
    toast(t('settings.backupnow_toast_title'), res.name, 'ok')
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
})
async function resetPreferences() {
  clearPrefs()
  applySite()
  resetCollapsed()
  await loadLocale(defaultLocale.value).catch(() => {})
  toast(t('settings.resetprefs_toast_title'), t('settings.resetprefs_toast_body'), 'warn')
}

onMounted(() => {
  loadGlobalConf()
  refreshSambaStatus().catch(() => {})
})
</script>

<template>
  <div class="settings-page">
    <div class="settings-tabs" role="tablist">
      <div v-for="tab in tabs" :key="tab.id" class="settings-tab" :class="{ active: activeTab === tab.id }" role="tab" tabindex="0" :aria-selected="activeTab === tab.id" @click="activeTab = tab.id" @keydown.enter="activeTab = tab.id" @keydown.space.prevent="activeTab = tab.id">
        {{ tab.label }}
      </div>
    </div>

    <SelfNotice />
    <RestartNotice />

    <div v-if="globalState !== 'ready' && ['service', 'security', 'logging'].includes(activeTab)" class="card">
      <LoadState :failed="globalState === 'failed'" @retry="loadGlobalConf" />
    </div>

    <div v-else style="display:flex;flex-direction:column;gap:14px">
      <template v-if="activeTab === 'general'">
        <div class="card">
          <div class="settings-group-head">
            <div class="settings-group-title">{{ t('settings.lang_group_title') }}</div>
            <div class="settings-group-sub">{{ t('settings.lang_group_sub') }}</div>
          </div>
          <div class="settings-group-body">
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.language_label') }}</div>
                <div class="settings-item-body">{{ t('settings.language_body') }}</div>
              </div>
              <select class="settings-select" :aria-label="t('settings.language_label')" :value="defaultLocale" @change="onLocaleChange">
                <option v-for="l in LANGS" :key="l.id" :value="l.id">{{ l.label }}</option>
              </select>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.dateformat_label') }}</div>
                <div class="settings-item-body">{{ t('settings.dateformat_body') }}</div>
              </div>
              <select class="settings-select" :aria-label="t('settings.dateformat_label')" :value="dateFormat" @change="onDateFormatChange">
                <option v-for="o in dateFormatOptions" :key="o.key" :value="o.key">{{ o.preview }}</option>
              </select>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.theme_label') }}</div>
                <div class="settings-item-body">{{ t('settings.site_theme_body') }}</div>
              </div>
              <select class="settings-select" :aria-label="t('settings.theme_label')" :value="defaultTheme" @change="onSiteLook('default_theme', $event.target.value, ownMode, 'settings.theme_label')">
                <option v-for="m in ['light', 'dark', 'system']" :key="m" :value="m">{{ t('settings.theme_' + m) }}</option>
              </select>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('profile.accent_label') }}</div>
                <div class="settings-item-body">{{ t('settings.site_accent_body') }}</div>
              </div>
              <div class="profile-accent-row">
                <button
                  v-for="a in ACCENTS" :key="a.id" type="button"
                  class="profile-accent-swatch" :aria-pressed="defaultAccent === a.color" :aria-label="t('profile.accent_name_' + a.id)"
                  :style="{ background: a.color, borderColor: defaultAccent === a.color ? 'var(--text)' : 'transparent' }"
                  :title="t('profile.accent_name_' + a.id)" @click="onSiteLook('default_accent', a.color, ownAccent, 'profile.accent_label')"
                >
                  <Icon name="check" :size="16" bold v-if="defaultAccent === a.color" stroke="#fff" />
                </button>
              </div>
            </div>
          </div>
        </div>

        <AboutCard :check-daily="raw.update_check !== 'false'" @toggle="onSettingToggle('update_check', 'settings.update_daily_label')" />
      </template>

      <template v-else-if="activeTab === 'service'">
        <div class="card">
          <div class="settings-group-head">
            <div class="settings-group-title">{{ t('settings.svc_group_title') }}</div>
            <div class="settings-group-sub">{{ t('settings.svc_group_sub') }}</div>
          </div>
          <div class="settings-group-body">
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">smbd</div>
                <div class="settings-item-body">{{ t('settings.svc_smbd_body', { state: serviceStateLabel(sambaStatus.services.smbd, t) }) }}</div>
              </div>
              <button type="button" class="settings-action-btn" @click="runServiceAction('smbd', 'reload', 'settings.svc_action_reload')">{{ t('settings.svc_action_reload') }}</button>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">nmbd</div>
                <div class="settings-item-body">{{ t('settings.svc_nmbd_body', { state: serviceStateLabel(nmbdOff() ? 'off' : sambaStatus.services.nmbd, t) }) }}</div>
              </div>
              <button v-if="!nmbdOff()" type="button" class="settings-action-btn settings-action-btn-danger" @click="runServiceAction('nmbd', 'restart', 'settings.svc_action_restart')">{{ t('settings.svc_action_restart') }}</button>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">sambly</div>
                <div class="settings-item-body">{{ t('settings.self_panel') }} · {{ t('settings.self_file') }} <span class="svc-path">{{ self.config_path }}</span></div>
              </div>
              <button type="button" class="settings-action-btn" :disabled="self.restarting || !!self.config_error" @click="restartSelf">{{ t(self.restarting ? 'settings.self_restarting' : 'settings.svc_action_restart') }}</button>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.svc_netbios_label') }}</div>
                <div class="settings-item-body">{{ t('settings.svc_netbios_body') }}</div>
              </div>
              <Toggle :on="!!globalConf.netbios" :label="t('settings.svc_netbios_label')" @click="toggleNetbios" />
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.svc_autostart_label') }}</div>
                <div class="settings-item-body">{{ t('settings.svc_autostart_body') }}</div>
              </div>
              <Toggle :on="autostartOn" :label="t('settings.svc_autostart_label')" @click="toggleAutostart" />
            </div>
          </div>
        </div>

        <div class="card">
          <div class="settings-group-head">
            <div class="settings-group-title">{{ t('settings.ident_group_title') }}</div>
          </div>
          <div class="settings-group-body">
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.ident_workgroup_label') }}</div>
                <div class="settings-item-body">{{ t('settings.ident_workgroup_body') }}</div>
              </div>
              <input class="settings-text-input" :aria-label="t('settings.ident_workgroup_label')" :value="globalConf.workgroup" :placeholder="t('settings.value_samba_default')" @change="onGlobalTextChange('workgroup', 'settings.ident_workgroup_label', $event)">
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.ident_netbios_label') }}</div>
                <div class="settings-item-body">{{ t('settings.ident_netbios_body') }}</div>
              </div>
              <input class="settings-text-input" :aria-label="t('settings.ident_netbios_label')" :value="globalConf.netbios_name" :placeholder="t('settings.value_samba_default')" @change="onGlobalTextChange('netbios_name', 'settings.ident_netbios_label', $event)">
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.ident_serverstring_label') }}</div>
                <div class="settings-item-body">{{ t('settings.ident_serverstring_body') }}</div>
              </div>
              <input class="settings-text-input" :aria-label="t('settings.ident_serverstring_label')" :value="globalConf.server_string" :placeholder="t('settings.value_samba_default')" @change="onGlobalTextChange('server_string', 'settings.ident_serverstring_label', $event)">
            </div>
          </div>
        </div>
      </template>

      <template v-else-if="activeTab === 'security'">
        <div class="card">
          <div class="settings-group-head">
            <div class="settings-group-title">{{ t('settings.proto_group_title') }}</div>
            <div class="settings-group-sub">{{ t('settings.proto_group_sub') }}</div>
          </div>
          <div class="settings-group-body">
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.proto_minproto_label') }}</div>
                <div class="settings-item-body">{{ t('settings.proto_minproto_body') }}</div>
              </div>
              <select class="settings-select" :aria-label="t('settings.proto_minproto_label')" :value="globalConf.min_protocol" @change="onGlobalSelectChange('min_protocol', 'settings.proto_minproto_label', $event)">
                <option value="">{{ t('settings.value_samba_default') }}</option>
                <option v-for="o in globalOptions('min_protocol')" :key="o" :value="o">{{ PROTOCOL_LABELS[o] || o }}</option>
              </select>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.proto_signing_label') }}</div>
                <div class="settings-item-body">{{ t('settings.proto_signing_body') }}</div>
              </div>
              <select class="settings-select" :aria-label="t('settings.proto_signing_label')" :value="globalConf.server_signing" @change="onGlobalSelectChange('server_signing', 'settings.proto_signing_label', $event)">
                <option value="">{{ t('settings.value_samba_default') }}</option>
                <option v-for="o in globalOptions('server_signing')" :key="o" :value="o">{{ o }}</option>
              </select>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.proto_encrypt_label') }}</div>
                <div class="settings-item-body">{{ t('settings.proto_encrypt_body') }}</div>
              </div>
              <select class="settings-select" :aria-label="t('settings.proto_encrypt_label')" :value="globalConf.smb_encrypt" @change="onGlobalSelectChange('smb_encrypt', 'settings.proto_encrypt_label', $event)">
                <option value="">{{ t('settings.value_samba_default') }}</option>
                <option v-for="o in globalOptions('smb_encrypt')" :key="o" :value="o">{{ o }}</option>
              </select>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.proto_anon_label') }}</div>
                <div class="settings-item-body">{{ t('settings.proto_anon_body') }}</div>
              </div>
              <Toggle :on="!!globalConf.restrict_anonymous" :label="t('settings.proto_anon_label')" @click="onGlobalToggle('restrict_anonymous', 'settings.proto_anon_label')" />
            </div>
          </div>
        </div>

        <NetworkAccess :conf="globalConf" :save="updateGlobalConf" />

        <div class="card">
          <div class="settings-group-head">
            <div class="settings-group-title">{{ t('settings.access_group_title') }}</div>
          </div>
          <div class="settings-group-body">
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.access_timeout_label') }}</div>
                <div class="settings-item-body">{{ t('settings.access_timeout_body') }}</div>
              </div>
              <select class="settings-select" :aria-label="t('settings.access_timeout_label')" :value="raw.session_timeout_minutes" @change="onSettingSelect('session_timeout_minutes', $event.target.value, 'settings.access_timeout_label')">
                <option value="15">{{ t('settings.access_timeout_15') }}</option>
                <option value="30">{{ t('settings.access_timeout_30') }}</option>
                <option value="120">{{ t('settings.access_timeout_120') }}</option>
              </select>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.access_lockout_label') }}</div>
                <div class="settings-item-body">{{ t('settings.access_lockout_body') }}</div>
              </div>
              <select class="settings-select" :aria-label="t('settings.access_lockout_label')" :value="raw.login_lockout" @change="onSettingSelect('login_lockout', $event.target.value, 'settings.access_lockout_label')">
                <option value="3:15">{{ t('settings.access_lockout_3_15') }}</option>
                <option value="5:15">{{ t('settings.access_lockout_5_15') }}</option>
                <option value="10:60">{{ t('settings.access_lockout_10_60') }}</option>
              </select>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.access_audit_label') }}</div>
                <div class="settings-item-body">{{ t('settings.access_audit_body') }}</div>
              </div>
              <Toggle :on="raw.audit_enabled === 'true'" :label="t('settings.access_audit_label')" @click="onSettingToggle('audit_enabled', 'settings.access_audit_label')" />
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.access_retention_label') }}</div>
                <div class="settings-item-body">{{ t('settings.access_retention_body') }}</div>
              </div>
              <select class="settings-select" :aria-label="t('settings.access_retention_label')" :value="raw.audit_retention_days" @change="onSettingSelect('audit_retention_days', $event.target.value, 'settings.access_retention_label')">
                <option value="7">{{ t('settings.access_retention_7') }}</option>
                <option value="30">{{ t('settings.access_retention_30') }}</option>
                <option value="60">{{ t('settings.access_retention_60') }}</option>
                <option value="90">{{ t('settings.access_retention_90') }}</option>
              </select>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.access_confirmdanger_label') }}</div>
                <div class="settings-item-body">{{ t('settings.access_confirmdanger_body') }}</div>
              </div>
              <Toggle :on="raw.confirm_dangerous_actions === 'true'" :label="t('settings.access_confirmdanger_label')" @click="onSettingToggle('confirm_dangerous_actions', 'settings.access_confirmdanger_label')" />
            </div>
          </div>
        </div>
      </template>

      <template v-else-if="activeTab === 'files'">
        <div class="card">
          <div class="settings-group-head">
            <div class="settings-group-title">{{ t('settings.files_browser_group_title') }}</div>
            <div class="settings-group-sub">{{ t('settings.files_browser_group_sub') }}</div>
          </div>
          <div class="settings-group-body">
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.default_view_label') }}</div>
                <div class="settings-item-body">{{ t('settings.default_view_body') }}</div>
              </div>
              <div class="settings-viewpick">
                <button type="button" class="settings-viewpick-btn" :class="{ active: defaultView === 'list' }" :aria-pressed="defaultView === 'list'" @click="onDefaultViewChange('list')">
                  <Icon name="list" :size="16" />
                  {{ t('settings.view_list_label') }}
                </button>
                <button type="button" class="settings-viewpick-btn" :class="{ active: defaultView === 'grid' }" :aria-pressed="defaultView === 'grid'" @click="onDefaultViewChange('grid')">
                  <Icon name="layout-grid" :size="16" />
                  {{ t('settings.view_grid_label') }}
                </button>
              </div>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.show_hidden_label') }}</div>
                <div class="settings-item-body">{{ t('settings.show_hidden_body', { key: hiddenKey }) }}</div>
              </div>
              <Toggle :on="defaultShowHidden === 'true'" :label="t('settings.show_hidden_label')" @click="onShowHiddenToggle" />
            </div>
          </div>
        </div>

        <div class="card">
          <div class="settings-group-head">
            <div class="settings-group-title">{{ t('settings.alerts_group_title') }}</div>
            <div class="settings-group-sub">{{ t('settings.alerts_group_sub') }}</div>
          </div>
          <div class="settings-group-body">
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.alerts_diskalert_label') }}</div>
                <div class="settings-item-body">{{ t('settings.alerts_diskalert_body') }}</div>
              </div>
              <select class="settings-select" :aria-label="t('settings.alerts_diskalert_label')" :value="raw.disk_alert_threshold" @change="onSettingSelect('disk_alert_threshold', $event.target.value, 'settings.alerts_diskalert_label')">
                <option value="70">{{ formatPercent(70) }}</option>
                <option value="75">{{ formatPercent(75) }}</option>
                <option value="80">{{ formatPercent(80) }}</option>
                <option value="85">{{ formatPercent(85) }}</option>
                <option value="90">{{ formatPercent(90) }}</option>
                <option value="95">{{ formatPercent(95) }}</option>
              </select>
            </div>
          </div>
        </div>

        <div class="card">
          <div class="settings-group-head">
            <div class="settings-group-title">{{ t('settings.sharedefaults_group_title') }}</div>
            <div class="settings-group-sub">{{ t('settings.sharedefaults_group_sub') }}</div>
          </div>
          <div class="settings-group-body">
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.sharedefaults_createmask_label') }}</div>
                <div class="settings-item-body">{{ t('settings.sharedefaults_createmask_body') }}</div>
              </div>
              <input class="settings-text-input settings-text-mono" :aria-label="t('settings.sharedefaults_createmask_label')" :value="raw.share_default_create_mask" @change="onMaskInput('share_default_create_mask', 'settings.sharedefaults_createmask_label', $event)">
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.sharedefaults_dirmask_label') }}</div>
                <div class="settings-item-body">{{ t('settings.sharedefaults_dirmask_body') }}</div>
              </div>
              <input class="settings-text-input settings-text-mono" :aria-label="t('settings.sharedefaults_dirmask_label')" :value="raw.share_default_dir_mask" @change="onMaskInput('share_default_dir_mask', 'settings.sharedefaults_dirmask_label', $event)">
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.sharedefaults_recycle_label') }}</div>
                <div class="settings-item-body">{{ t('settings.sharedefaults_recycle_body') }}</div>
              </div>
              <Toggle :on="raw.share_default_recycle === 'true'" :label="t('settings.sharedefaults_recycle_label')" @click="onSettingToggle('share_default_recycle', 'settings.sharedefaults_recycle_label')" />
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.sharedefaults_veto_label') }}</div>
                <div class="settings-item-body">{{ t('settings.sharedefaults_veto_body') }}</div>
              </div>
              <Toggle :on="raw.share_default_veto === 'true'" :label="t('settings.sharedefaults_veto_label')" @click="onSettingToggle('share_default_veto', 'settings.sharedefaults_veto_label')" />
            </div>
          </div>
        </div>
      </template>

      <template v-else-if="activeTab === 'logging'">
        <div class="card">
          <div class="settings-group-head">
            <div class="settings-group-title">{{ t('settings.log_group_title') }}</div>
            <div class="settings-group-sub">{{ t('settings.log_group_sub') }}</div>
          </div>
          <div class="settings-group-body">
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.log_level_label') }}</div>
                <div class="settings-item-body">{{ t('settings.log_level_body') }}</div>
              </div>
              <select class="settings-select" :aria-label="t('settings.log_level_label')" :value="globalConf.log_level" @change="onGlobalSelectChange('log_level', 'settings.log_level_label', $event)">
                <option value="">{{ t('settings.value_samba_default') }}</option>
                <option v-for="o in globalOptions('log_level')" :key="o" :value="o">{{ o }}</option>
              </select>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.log_maxsize_label') }}</div>
                <div class="settings-item-body">{{ t('settings.log_maxsize_body') }}</div>
              </div>
              <input class="settings-text-input settings-text-mono" :aria-label="t('settings.log_maxsize_label')" :value="globalConf.max_log_size" :placeholder="t('settings.value_samba_default')" @change="onMaxLogSizeChange">
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.log_fullaudit_label') }}</div>
                <div class="settings-item-body">{{ t('settings.log_fullaudit_body') }}</div>
              </div>
              <Toggle :on="!!globalConf.full_audit" :label="t('settings.log_fullaudit_label')" @click="onGlobalToggle('full_audit', 'settings.log_fullaudit_label')" />
            </div>
          </div>
        </div>

        <div class="card">
          <div class="settings-group-head">
            <div class="settings-group-title">{{ t('settings.maint_group_title') }}</div>
          </div>
          <div class="settings-group-body">
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.maint_backupnow_label') }}</div>
                <div class="settings-item-body">{{ t('settings.maint_backupnow_body') }}</div>
              </div>
              <button type="button" class="settings-action-btn" @click="createBackupNow">{{ t('settings.maint_backupnow_action') }}</button>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.maint_backupkeep_label') }}</div>
                <div class="settings-item-body">{{ t('settings.maint_backupkeep_body') }}</div>
              </div>
              <select class="settings-select" :aria-label="t('settings.maint_backupkeep_label')" :value="raw.conf_backup_keep" @change="onSettingSelect('conf_backup_keep', $event.target.value, 'settings.maint_backupkeep_label')">
                <option v-for="n in ['10', '20', '50', '100']" :key="n" :value="n">{{ t('settings.maint_backupkeep_option', { n }) }}</option>
              </select>
            </div>
            <div class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ t('settings.maint_resetprefs_label') }}</div>
                <div class="settings-item-body">{{ t('settings.maint_resetprefs_body') }}</div>
              </div>
              <button type="button" class="settings-action-btn settings-action-btn-danger" @click="resetPreferences">{{ t('settings.maint_resetprefs_action') }}</button>
            </div>
          </div>
        </div>
      </template>
    </div>
  </div>
</template>
