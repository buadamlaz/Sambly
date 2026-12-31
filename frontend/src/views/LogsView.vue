<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useToast } from '../toast'
import { nmbdOff } from '../samba'

const { t } = useI18n()
const { show: toast } = useToast()

// Reads smbd's own real
// log file (internal/samba/logs.go resolves the actual configured path,
// falling back to Samba's Debian/Ubuntu default -- never a client-
// supplied path). Samba's numeric log level has no "info/warn/error/auth"
// concept of its own; the backend classifies level 0 as error, 1 as
// warn, 2+ as info, and anything matching an auth-related keyword as
// auth regardless of level (see classifyBucket in logs.go) -- a best-
// effort classification, not an exact one, verified against a real
// production log.smbd.
const LEVELS = ['all', 'info', 'warn', 'error', 'auth']
const selectedLevel = ref('all')
const query = ref('')
const streaming = ref(true)
const rows = ref([])
const counts = ref({ all: 0, info: 0, warn: 0, error: 0, auth: 0 })
const totalLines = ref(0)
const logPath = ref('')
const logLevelConfigured = ref('0')
const maxLogSizeKB = ref(5000) // Samba's own real default when max_log_size is unset
const loadError = ref(false)
let pollTimer = null

// Second tab: what shares were told to record about their files. Samba can
// only write that to the system journal, so it has its own endpoint.
const OPS = ['all', 'write', 'delete', 'rename', 'mkdir']
const route = useRoute()
const router = useRouter()
const TABS = ['service', 'nmbd', 'files']
const tab = ref(TABS.includes(route.query.tab) ? route.query.tab : 'service')
const daemon = computed(() => (tab.value === 'nmbd' ? 'nmbd' : 'smbd'))
const loaded = ref(false)
const selectedOp = ref('all')
const fileOps = ref({ enabled: true, total: 0, counts: {}, lines: [] })
const fileError = ref('')
async function loadFileOps() {
  const op = selectedOp.value
  try {
    const res = await api.get(`/api/v1/samba/logs/files?op=${op}`)
    if (op !== selectedOp.value) return
    fileOps.value = res
    fileError.value = ''
  } catch (err) {
    fileError.value = err.message
  }
}
async function reload() {
  await (tab.value === 'files' ? loadFileOps() : loadLogs())
  loaded.value = true
}
function pickTab(id) {
  if (id === tab.value) return
  tab.value = id
  loaded.value = false
  rows.value = []
  query.value = ''
  router.replace({ query: id === 'service' ? {} : { tab: id } })
  reload()
}
function pickOp(id) {
  selectedOp.value = id
  loadFileOps()
}
const filteredOps = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return fileOps.value.lines
  return fileOps.value.lines.filter((r) => `${r.user} ${r.ip} ${r.path} ${r.to}`.toLowerCase().includes(q))
})
const opButtons = computed(() => OPS.map((id) => ({ id, label: t(`logs.op_${id}`), count: fileOps.value.counts[id] ?? 0 })))
const OP_COLORS = { write: '#5BC8A8', mkdir: '#5BC8A8', rename: '#FBBF24', delete: '#FF7A6E', other: '#A78BFA' }
function opLabel(r) {
  return r.op === 'other' ? r.raw : t(`logs.op_${r.op}`)
}
const opsCountLabel = computed(() => t('logs.ops_count_label', { shown: filteredOps.value.length, total: fileOps.value.total }))

async function loadGlobalConfig() {
  try {
    const res = await api.get('/api/v1/samba/global')
    logLevelConfigured.value = res.log_level || '0'
    maxLogSizeKB.value = res.max_log_size ? Number(res.max_log_size) : 5000
  } catch (err) {
    // informational only -- the terminal header hint just keeps its default
  }
}

async function loadLogs() {
  const from = daemon.value
  const level = selectedLevel.value
  try {
    const res = await api.get(`/api/v1/samba/logs?service=${from}&level=${level}`)
    if (from !== daemon.value || level !== selectedLevel.value) return // another tab was opened meanwhile
    rows.value = res.lines || []
    counts.value = res.counts || counts.value
    totalLines.value = res.total || 0
    logPath.value = res.path || ''
    loadError.value = false
  } catch (err) {
    if (from === daemon.value) loadError.value = true
  }
}

function pickLevel(id) {
  if (id === selectedLevel.value) return
  selectedLevel.value = id
  loadLogs()
}

// The search box filters the already-fetched rows entirely in the
// browser (no request per keystroke) -- level is still a server-side
// filter since it changes which lines get fetched at all.
const filteredRows = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return rows.value
  return rows.value.filter((r) => (r.msg + ' ' + r.svc + ' ' + r.lvl).toLowerCase().includes(q))
})

function startPolling() {
  stopPolling()
  pollTimer = setInterval(reload, 2000)
}
function stopPolling() {
  if (pollTimer) clearInterval(pollTimer)
  pollTimer = null
}
function toggleStream() {
  streaming.value = !streaming.value
  if (streaming.value) {
    reload()
    startPolling()
  } else {
    stopPolling()
  }
}

function clearView() {
  // Or the next update would bring everything back.
  if (streaming.value) toggleStream()
  if (tab.value === 'files') fileOps.value = { ...fileOps.value, lines: [] }
  else rows.value = []
  toast(t('logs.cleared_toast_title'), t('logs.cleared_toast_body'), 'ok')
}

function downloadLog() {
  window.location.href = '/api/v1/samba/logs/download?service=' + daemon.value
}

const maxLogSizeLabel = computed(() => {
  // Samba's own "max log size" default is 5000 KB -- rounding with 1000
  // (not 1024) is what makes that read as a clean "5 MB" instead of 4.9.
  const mb = maxLogSizeKB.value / 1000
  return mb >= 1 ? `${mb % 1 === 0 ? mb.toFixed(0) : mb.toFixed(1)} MB` : `${maxLogSizeKB.value} KB`
})
const countLabel = computed(() => t('logs.count_label', { shown: String(filteredRows.value.length), total: String(totalLines.value) }))
const levelHintLabel = computed(() => t('logs.level_hint', { level: logLevelConfigured.value, size: maxLogSizeLabel.value }))
const levelButtons = computed(() => LEVELS.map((id) => ({ id, label: t(`logs.level_${id}`), count: counts.value[id] ?? 0 })))

function levelColor(lvl) {
  return { error: '#FF7A6E', warn: '#FBBF24', auth: '#A78BFA', info: '#5BC8A8' }[lvl] || '#5BC8A8'
}
// Plain JS uppercase (not CSS text-transform) so this stays "Info" and
// never the Turkish-locale dotted "İnfo" -- see levelColor's sibling fix
// in shell.css history.
function levelLabel(lvl) {
  return lvl.charAt(0).toUpperCase() + lvl.slice(1)
}
function msgColor(lvl) {
  return { error: '#FFC9C3', warn: '#F2E2BE' }[lvl] || '#C3CADB'
}

onMounted(() => {
  loadGlobalConfig()
  reload()
  startPolling()
})
onUnmounted(() => {
  stopPolling()
})
</script>

<template>
  <div class="logs-page">
    <div class="settings-tabs" role="tablist">
      <div v-for="id in TABS" :key="id" class="settings-tab" :class="{ active: tab === id }" role="tab" tabindex="0" :aria-selected="tab === id" @click="pickTab(id)" @keydown.enter="pickTab(id)" @keydown.space.prevent="pickTab(id)">
        {{ t('logs.tab_' + id) }}
      </div>
    </div>

    <div class="logs-topbar">
      <div v-if="tab === 'files'" class="logs-level-group">
        <button
          v-for="o in opButtons" :key="o.id" type="button" class="logs-level-btn"
          :class="{ 'logs-level-btn-active': selectedOp === o.id }" :aria-pressed="selectedOp === o.id" @click="pickOp(o.id)"
        >{{ o.label }} <span class="logs-level-count">{{ o.count }}</span></button>
      </div>
      <div v-else class="logs-level-group">
        <button
          v-for="lv in levelButtons"
          :key="lv.id"
          type="button"
          class="logs-level-btn"
          :class="{ 'logs-level-btn-active': selectedLevel === lv.id }"
          :aria-pressed="selectedLevel === lv.id"
          @click="pickLevel(lv.id)"
        >{{ lv.label }} <span class="logs-level-count">{{ lv.count }}</span></button>
      </div>
      <div class="logs-search">
        <Icon name="search" :size="14" class="logs-search-icon" />
        <input v-model="query" :aria-label="t('logs.search_placeholder')" :placeholder="t('logs.search_placeholder')" class="logs-search-input" />
      </div>
      <div style="flex:1"></div>
      <button type="button" class="logs-stream-btn" :aria-pressed="streaming" :class="{ 'logs-stream-btn-live': streaming }" @click="toggleStream">
        <span class="logs-stream-dot" :class="{ 'logs-stream-dot-live': streaming }"></span>
        {{ streaming ? t('logs.streaming') : t('logs.paused') }}
      </button>
      <button v-if="tab !== 'files'" type="button" class="btn btn-secondary" @click="downloadLog">{{ t('logs.download') }}</button>
      <button type="button" class="btn btn-secondary" @click="clearView">{{ t('logs.clear_view') }}</button>
    </div>

    <div v-if="tab === 'files'" class="logs-terminal">
      <div class="logs-terminal-head">
        <span class="logs-terminal-path">journalctl -t smbd_audit</span>
        <span class="logs-terminal-count">{{ opsCountLabel }}</span>
      </div>
      <div class="logs-terminal-body">
        <div v-if="fileError" class="logs-empty">{{ fileError }}</div>
        <template v-else>
          <div v-for="(r, i) in filteredOps" :key="i" class="logs-row">
            <span class="logs-row-ts">{{ r.ts }}</span>
            <span class="logs-row-op" :style="{ color: OP_COLORS[r.op] }" :title="r.raw">{{ opLabel(r) }}</span>
            <span class="logs-row-user" :title="r.user + ' · ' + r.ip">{{ r.user }}</span>
            <span class="logs-row-msg" style="color:#C3CADB">{{ r.path }}<template v-if="r.to"> → {{ r.to }}</template><span v-if="r.count > 1" class="logs-level-count"> ×{{ r.count }}</span></span>
          </div>
          <div v-if="!filteredOps.length" class="logs-empty">{{ t(!loaded ? 'common.loading' : fileOps.enabled ? 'logs.ops_empty' : 'logs.ops_disabled') }}</div>
        </template>
      </div>
    </div>

    <div v-else class="logs-terminal">
      <div class="logs-terminal-head">
        <span class="logs-terminal-path">{{ logPath }}</span>
        <span class="logs-terminal-count">{{ countLabel }}</span>
        <span class="logs-terminal-hint">{{ levelHintLabel }}</span>
      </div>
      <div class="logs-terminal-body">
        <div v-if="loadError" class="logs-empty">{{ t('logs.load_error') }}</div>
        <template v-else>
          <div v-for="(r, i) in filteredRows" :key="i" class="logs-row">
            <span class="logs-row-ts">{{ r.ts }}</span>
            <span class="logs-row-lvl" :style="{ color: levelColor(r.lvl) }">{{ levelLabel(r.lvl) }}</span>
            <span class="logs-row-svc" :title="r.func">{{ r.svc }}</span>
            <span class="logs-row-msg" :style="{ color: msgColor(r.lvl) }">{{ r.msg }}</span>
          </div>
          <div v-if="!filteredRows.length" class="logs-empty">{{ t(!loaded ? 'common.loading' : totalLines ? 'logs.empty_state' : 'logs.empty_file') }}</div>
        </template>
      </div>
    </div>

    <div class="logs-note">
      <Icon name="info" :size="16" stroke="var(--text3)" class="logs-note-icon" />
      <div class="logs-note-body">{{ t(tab === 'files' ? 'logs.ops_note' : tab === 'service' ? 'logs.privacy_note' : nmbdOff() ? 'logs.nmbd_off_note' : 'logs.nmbd_note') }}</div>
    </div>
  </div>
</template>
