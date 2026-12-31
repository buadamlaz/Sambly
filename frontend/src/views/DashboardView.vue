<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { RouterLink, useRouter } from 'vue-router'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useToast } from '../toast'
import { useConfirm } from '../confirm'
import RestartNotice from '../components/RestartNotice.vue'
import SelfNotice from '../components/SelfNotice.vue'
import { self, useSelfRestart } from '../self'
import { sambaStatus, refreshSambaStatus, serviceStateLabel } from '../samba'
import { useSettings } from '../settings'
import { durationSince, formatDuration, formatPercent, formatRate, formatSize } from '../format'

const { t } = useI18n()
const { show: toast } = useToast()
const { show: confirmShow } = useConfirm()
const { formatDate, diskLevel } = useSettings()
const router = useRouter()


const STATE_TEXT = { running: 'var(--ok-text)', error: 'var(--err-text)' }
const STATE_COLOR = { running: 'var(--ok)', stopped: 'var(--text3)', error: 'var(--err)', not_installed: 'var(--text3)' }
const restartSelf = useSelfRestart()
const ACTION_ICONS = {
  reload: { icon: 'rotate-cw', color: 'var(--text2)' },
  restart: { icon: 'power', color: 'var(--warn)' },
  stop: { icon: 'square', color: 'var(--err)' },
  start: { icon: 'play', color: 'var(--ok)' },
}
const notDetected = () => t('dashboard.not_detected')

const shares = ref([])
const sessions = ref([])
const openFiles = ref([])
const users = ref([])
const groups = ref([])
const auditEntries = ref([])
const volumes = ref([])

function stateColor(s) { return STATE_COLOR[s] || 'var(--text3)' }

function actionsFor(state) {
  if (state === 'not_installed') return [{ action: null, label: t('dashboard.not_configured'), disabled: true }]
  if (state === 'running') return ['reload', 'restart', 'stop'].map((a) => ({ action: a, label: t('dashboard.' + a) }))
  if (state === 'error') return ['start', 'stop'].map((a) => ({ action: a, label: t('dashboard.' + a) }))
  return [{ action: 'start', label: t('dashboard.start') }]
}
function actionMeta(a) {
  return a.action ? ACTION_ICONS[a.action] : { icon: 'triangle-alert', color: 'var(--text3)' }
}


function auditColor(rec) {
  if (rec.result !== 'ok') return 'var(--err)'
  if (rec.action.startsWith('auth')) return 'var(--warn)'
  return 'var(--ok)'
}
function auditTime(ts) {
  return formatDate(ts)
}

function confirmServiceAction(service, action) {
  const isSafe = action === 'reload' || action === 'start'
  const actionLabel = t('dashboard.' + action)
  confirmShow({
    title: t('dashboard.confirm_' + action + '_title', { service }),
    body: t('dashboard.confirm_' + action + '_body'),
    detail: `systemctl ${action} ${service}`,
    impact: isSafe ? null : t('dashboard.confirm_impact'),
    actionLabel,
    color: isSafe ? 'var(--brand)' : 'var(--err)',
    soft: isSafe ? 'var(--brand-soft)' : 'var(--err-soft)',
    icon: 'rotate-cw',
    dangerous: !isSafe,
    onConfirm: async () => {
      try {
        await api.post(`/api/v1/samba/services/${service}/${action}`)
        toast(t('dashboard.done_' + action, { service }), '', 'ok')
        load()
      } catch (err) {
        toast(t('dashboard.action_error_title', { service }), err.message, 'err')
      }
    },
  })
}

// Stats row, "Active sessions" and "Share usage" all read data this app
// already fetches elsewhere (Sessions/OpenFiles/Users/Shares APIs) --
// each source is fetched independently and defaults to [] on failure so
// one unavailable subsystem (e.g. smbd stopped) degrades only its own
// card instead of blanking the whole dashboard.
const failed = ref({}) // which of them could not be read
const loaded = ref(false)
async function safeGet(url, key) {
  try {
    const res = await api.get(url)
    failed.value[key] = false
    return res[key] || []
  } catch (err) {
    failed.value[key] = true
    return []
  }
}

async function load() {
  const [, sharesArr, sessionsArr, filesArr, usersArr, groupsArr, auditArr, volumesArr] = await Promise.all([
    refreshSambaStatus().catch(() => {}),
    safeGet('/api/v1/samba/shares', 'shares'),
    safeGet('/api/v1/samba/sessions', 'sessions'),
    safeGet('/api/v1/samba/openfiles', 'files'),
    safeGet('/api/v1/samba/users', 'users'),
    safeGet('/api/v1/samba/groups', 'groups'),
    safeGet('/api/v1/audit/recent?limit=4', 'entries'),
    safeGet('/api/v1/samba/volumes', 'volumes'),
  ])
  shares.value = sharesArr
  sessions.value = sessionsArr
  openFiles.value = filesArr
  users.value = usersArr
  groups.value = groupsArr
  auditEntries.value = auditArr
  volumes.value = volumesArr
  loaded.value = true
}
// An empty list is "none" only once it has really been read.
function emptyText(key, text) {
  if (!loaded.value) return t('common.loading')
  return failed.value[key] ? t('common.load_failed_title') : text
}

// ---- Network throughput card: real SMB traffic, sampled server-side
// every 2s from the kernel's own TCP counters for smbd's ports (Samba
// itself reports connections, not bytes -- see internal/samba/nettraffic.go).
// The card polls on the same cadence so the sparkline advances live. It
// only ever draws the last 10 minutes (minutes=10) even though the
// sampler itself retains a full hour -- the corner "peak" readout below
// still reflects that full hour, since the API's peak_bps always covers
// the whole retained window regardless of how much history is requested
// (see TrafficSampler.Snapshot). The full hour is there for a future
// Monitoring screen's own look-back picker (up to 60 min) over this same
// data, not for this card.
const NET_CHART_W = 600
const NET_CHART_H = 150
const NET_CHART_MINUTES = 10
const netHistory = ref([]) // combined (rx+tx) bytes/sec, oldest first, last 10 min only
const netNowBps = ref(0)
const netPeakBps = ref(0) // full 1h peak, independent of the 10-min sparkline above
let netTimer = null

async function loadNetwork() {
  try {
    const res = await api.get(`/api/v1/samba/network?minutes=${NET_CHART_MINUTES}`)
    netNowBps.value = (res.now_rx_bps || 0) + (res.now_tx_bps || 0)
    netPeakBps.value = res.peak_bps || 0
    netHistory.value = (res.history || []).map((p) => (p.rx_bps || 0) + (p.tx_bps || 0))
  } catch (err) {
    // informational only -- leave the last known values on screen
  }
}

const netNowLabel = computed(() => formatRate(netNowBps.value))
const netPeakLabel = computed(() => formatRate(netPeakBps.value))

const netLinePath = computed(() => {
  const pts = netHistory.value
  if (pts.length < 2) return ''
  // Scaled to the visible 10-minute window's own max, not the 1h peak
  // readout -- otherwise a burst from earlier in the hour would flatten
  // an otherwise-active-looking line down near the baseline.
  const scale = Math.max(...pts, 1)
  return pts
    .map((v, i) => {
      const x = (i / (pts.length - 1)) * NET_CHART_W
      const y = NET_CHART_H - (Math.min(v / scale, 1) * (NET_CHART_H - 10) + 5)
      return `${i === 0 ? 'M' : 'L'}${x.toFixed(1)},${y.toFixed(1)}`
    })
    .join(' ')
})
const netAreaPath = computed(() =>
  netLinePath.value ? `${netLinePath.value} L${NET_CHART_W},${NET_CHART_H} L0,${NET_CHART_H} Z` : ''
)

// ---- Storage warning banner: the fullest disk past Settings > Files &
// shares' threshold. A share is named if one lives on it, else the volume
// itself (Monitoring's Volumes list, read-only mounts left out). ----
const warnDisk = computed(() => {
  const fullest = (list) => list.filter((x) => diskLevel(x.pct)).sort((a, b) => b.pct - a.pct)[0]
  return fullest(shares.value.filter((s) => s.enabled).map((s) => ({ name: s.name, path: s.path, pct: s.disk_used_percent })))
    || fullest(volumes.value.filter((v) => !v.read_only).map((v) => ({ name: v.mount_point, path: v.mount_point, pct: v.used_percent })))
})

// ---- Storage stat tile: real aggregate across every physical volume
// Monitoring's own Volumes card reports (same /api/v1/samba/volumes
// source), not a share-level number -- a share can be a subdirectory of
// a volume another share also lives on, so summing shares would double
// count. null (not 0) when no real volume data came back, so the tile
// shows an honest "—" instead of a fabricated 0%. Read-only mounts are
// left out: they are always full and nothing can be stored there. ----
const storageSummary = computed(() => {
  const vols = volumes.value.filter((v) => v.total_bytes > 0 && !v.read_only)
  if (!vols.length) return null
  const total = vols.reduce((a, v) => a + v.total_bytes, 0)
  const used = vols.reduce((a, v) => a + v.used_bytes, 0)
  return { pct: Math.round((used / total) * 100), used, total, count: vols.length }
})

// ---- Stats row ----
const stats = computed(() => {
  const guestCount = shares.value.filter((s) => s.guest).length
  const remoteN = sessions.value.filter((s) => s.network === 'tailscale').length
  const legacyN = sessions.value.filter((s) => (s.protocol || '').startsWith('SMB2')).length
  const sessSub = [t('dashboard.stat_sessions_sub_remote', { count: remoteN })]
  if (legacyN) sessSub.push(t('dashboard.stat_sessions_sub_legacy', { count: legacyN }))
  const exclusiveN = openFiles.value.filter((f) => f.oplock === 'EXCLUSIVE' || f.oplock === 'BATCH').length
  const enabledUserN = users.value.filter((u) => u.enabled).length
  const disabledUserN = users.value.length - enabledUserN

  const known = (key, n) => (loaded.value && !failed.value[key] ? String(n) : '—')
  return [
    { id: 'shares', label: t('dashboard.stat_shares'), value: known('shares', shares.value.filter((s) => s.enabled).length), unit: t('dashboard.stat_shares_unit', { total: shares.value.length }), sub: t('dashboard.stat_shares_sub', { count: guestCount }), icon: 'share-2', color: 'var(--brand)', soft: 'var(--brand-soft)', to: { name: 'shares' } },
    { id: 'sessions', label: t('dashboard.stat_sessions'), value: known('sessions', sessions.value.length), unit: t('dashboard.stat_sessions_unit'), sub: sessSub.join(' · '), icon: 'monitor-smartphone', color: 'var(--ok)', soft: 'var(--ok-soft)', to: { name: 'sessions' } },
    { id: 'openfiles', label: t('dashboard.stat_openfiles'), value: known('files', openFiles.value.length), unit: t('dashboard.stat_openfiles_unit'), sub: t('dashboard.stat_openfiles_sub', { count: exclusiveN }), icon: 'file-lock', color: 'var(--net)', soft: 'var(--info-soft)', to: { name: 'openfiles' } },
    { id: 'users', label: t('dashboard.stat_users'), value: known('users', enabledUserN), unit: t('dashboard.stat_users_unit'), sub: [t('dashboard.stat_users_sub_groups', { count: groups.value.length }), t('dashboard.stat_users_sub_disabled', { count: disabledUserN })].join(' · '), icon: 'users', color: 'var(--ram)', soft: 'var(--surface3)', to: { name: 'users' } },
    (() => {
      const st = storageSummary.value
      if (!st) return { id: 'storage', label: t('dashboard.stat_storage'), value: '—', unit: '', sub: t('dashboard.stat_storage_unavailable'), icon: 'hard-drive', color: 'var(--text3)', soft: 'var(--surface3)', to: { name: 'monitoring' } }
      return {
        id: 'storage', label: t('dashboard.stat_storage'), value: formatPercent(st.pct), unit: t('dashboard.stat_storage_unit'),
        sub: t('dashboard.stat_storage_sub', { used: formatSize(st.used), total: formatSize(st.total), count: st.count }),
        icon: 'hard-drive', color: diskLevel(st.pct) ? `var(--${diskLevel(st.pct)})` : 'var(--stor)', soft: diskLevel(st.pct) ? `var(--${diskLevel(st.pct)}-soft)` : 'var(--ok-soft)', to: { name: 'monitoring' },
      }
    })(),
  ]
})

// ---- Active sessions (top 4, real data from the Sessions API) ----
const topSessions = computed(() =>
  sessions.value.slice(0, 4).map((s) => ({
    key: s.pid + '-' + s.share,
    pid: s.pid,
    user: s.user || t('sessions.unknown_user'),
    initials: (s.user || '?').slice(0, 2).toUpperCase(),
    machine: s.machine,
    protocol: s.protocol || '—',
    share: s.share,
    dur: durationSince(s.connected_at),
    netLabel: s.network === 'tailscale' ? t('sessions.network_tailscale') : s.network === 'lan' ? t('sessions.network_lan') : '—',
    netSoft: s.network === 'tailscale' ? 'var(--surface3)' : 'var(--ok-soft)',
    netColor: s.network === 'tailscale' ? 'var(--ram-text)' : 'var(--ok-text)',
  }))
)

const oldestSessionDur = computed(() => {
  const withTime = sessions.value.filter((s) => s.connected_at)
  if (!withTime.length) return null
  const oldest = withTime.reduce((a, b) => (new Date(a.connected_at) < new Date(b.connected_at) ? a : b))
  return durationSince(oldest.connected_at)
})
const sessionSummary = computed(() => t('dashboard.session_summary', {
  count: sessions.value.length,
  handles: openFiles.value.length,
  oldest: oldestSessionDur.value || '—',
}))

function disconnectSession(row) {
  confirmShow({
    title: t('sessions.confirm_disconnect_title', { user: row.user }),
    body: t('sessions.confirm_disconnect_body', { share: row.share }),
    detail: `smbcontrol ${row.pid} close-share ${row.share}`,
    impact: t('sessions.confirm_disconnect_impact'),
    actionLabel: t('sessions.disconnect_action'),
    color: 'var(--err)',
    soft: 'var(--err-soft)',
    icon: 'power',
    dangerous: true,
    onConfirm: async () => {
      try {
        await api.post('/api/v1/samba/sessions/disconnect', { pid: row.pid, service: row.share })
        toast(t('sessions.disconnect_ok_title'), row.user, 'ok')
        load()
      } catch (err) {
        toast(t('common.error_title'), err.message, 'err')
      }
    },
  })
}

// ---- Share usage (real per-share filesystem usage, same source the
// Shares screen uses -- not a quota, Sambly has no quota system) ----
const shareUsage = computed(() =>
  shares.value.map((sh) => {
    const pct = typeof sh.disk_used_percent === 'number' ? sh.disk_used_percent : null
    return {
      name: sh.name,
      guest: sh.guest,
      ro: sh.read_only,
      off: !sh.enabled,
      pct,
      color: diskLevel(pct) ? `var(--${diskLevel(pct)})` : 'var(--brand)',
      text: `var(--${diskLevel(pct) || 'brand'}-text)`,
    }
  })
)

// ---- Quick actions ----
const quickActions = computed(() => [
  { id: 'share', label: t('dashboard.quick_create_share'), icon: 'share-2', run: () => router.push({ name: 'shares', query: { new: '1' } }) },
  { id: 'user', label: t('dashboard.quick_add_user'), icon: 'user-plus', run: () => router.push({ name: 'users', query: { new: '1' } }) },
  { id: 'smbconf', label: t('dashboard.quick_edit_smbconf'), icon: 'file-code', run: () => router.push({ name: 'smbconf' }) },
  { id: 'reload', label: t('dashboard.quick_reload_smbd'), icon: 'rotate-cw', run: () => confirmServiceAction('smbd', 'reload') },
])

onMounted(() => {
  load()
  loadNetwork()
  netTimer = setInterval(loadNetwork, 2000)
})
onUnmounted(() => {
  if (netTimer) clearInterval(netTimer)
})
</script>

<template>
  <div style="display:flex;flex-direction:column;gap:14px">
    <SelfNotice />
    <RestartNotice />
    <div v-if="warnDisk" class="dash-warn">
      <Icon name="triangle-alert" :size="18" stroke="var(--warn)" />
      <div class="dash-warn-body">
        <div class="dash-warn-title">{{ t('dashboard.disk_warn_title', { share: warnDisk.name, pct: warnDisk.pct }) }}</div>
        <div class="dash-warn-text">{{ t('dashboard.disk_warn_body', { path: warnDisk.path }) }}</div>
      </div>
      <button type="button" class="dash-warn-btn" @click="router.push({ name: 'monitoring', hash: '#volumes' })">{{ t('dashboard.disk_warn_review') }}</button>
    </div>

    <div class="dash-stats">
      <RouterLink v-for="s in stats" :key="s.id" :to="s.to" class="dash-stat-card">
        <div class="dash-stat-head">
          <div class="dash-stat-icon" :style="{ background: s.soft, color: s.color }">
            <Icon :name="s.icon" :size="16" />
          </div>
          <div class="dash-stat-label">{{ s.label }}</div>
        </div>
        <div class="dash-stat-value-row">
          <div class="dash-stat-value">{{ s.value }}</div>
          <div class="dash-stat-unit">{{ s.unit }}</div>
        </div>
        <div class="dash-stat-sub">{{ s.sub }}</div>
      </RouterLink>
    </div>

    <div class="dash-grid">
      <div class="dash-col">
        <div class="card">
          <div class="card-row-head">
            <div>
              <div class="card-title">{{ t('dashboard.network_title') }}</div>
              <div class="card-subtitle">{{ t('dashboard.network_sub') }}</div>
            </div>
            <div style="flex:1"></div>
            <div class="dash-net-readout-group">
              <div class="dash-net-readout">
                <div class="dash-net-readout-label">{{ t('dashboard.network_now') }}</div>
                <div class="dash-net-readout-value" style="color:var(--info-text)">{{ netNowLabel }}</div>
              </div>
              <div class="dash-net-readout">
                <div class="dash-net-readout-label">{{ t('dashboard.network_peak') }}</div>
                <div class="dash-net-readout-value">{{ netPeakLabel }}</div>
              </div>
            </div>
          </div>
          <div class="dash-net-chart">
            <svg viewBox="0 0 600 150" preserveAspectRatio="none" style="width:100%;height:150px;display:block">
              <defs>
                <linearGradient id="dashNetGrad" x1="0" y1="0" x2="0" y2="1">
                  <stop offset="0%" stop-color="var(--net)" stop-opacity=".30" />
                  <stop offset="100%" stop-color="var(--net)" stop-opacity="0" />
                </linearGradient>
              </defs>
              <path d="M0 37.5H600M0 75H600M0 112.5H600" stroke="var(--border)" stroke-width="1" stroke-dasharray="3 5" />
              <path :d="netAreaPath" fill="url(#dashNetGrad)" />
              <path :d="netLinePath" fill="none" stroke="var(--net)" stroke-width="2" stroke-linejoin="round" stroke-linecap="round" />
            </svg>
            <div class="dash-net-axis">
              <span>{{ t('dashboard.network_axis_start') }}</span><span>{{ t('dashboard.network_axis_p2') }}</span><span>{{ t('dashboard.network_axis_mid1') }}</span><span>{{ t('dashboard.network_axis_mid2') }}</span><span>{{ t('dashboard.network_axis_now') }}</span>
            </div>
          </div>
        </div>

        <div class="card">
          <div class="card-row-head">
            <div>
              <div class="card-title">{{ t('dashboard.active_sessions_title') }}</div>
              <div class="card-subtitle">{{ sessions.length ? sessionSummary : emptyText('sessions', t('dashboard.no_active_sessions')) }}</div>
            </div>
            <div style="flex:1"></div>
            <RouterLink :to="{ name: 'sessions' }" class="dash-outline-btn">{{ t('dashboard.all_sessions_button') }}</RouterLink>
          </div>
          <div v-if="!topSessions.length" class="audit-empty">{{ emptyText('sessions', t('dashboard.no_active_sessions')) }}</div>
          <div v-for="x in topSessions" :key="x.key" class="dash-sess-row">
            <div class="dash-sess-avatar">{{ x.initials }}</div>
            <div style="min-width:0;flex:1">
              <div class="dash-sess-name-row">
                <span>{{ x.user }}</span>
                <span class="dash-sess-net-badge" :style="{ background: x.netSoft, color: x.netColor }">{{ x.netLabel }}</span>
              </div>
              <div class="dash-sess-meta">{{ [x.machine, x.protocol].filter(Boolean).join(' · ') }}</div>
            </div>
            <div class="dash-sess-where">
              <div class="dash-sess-share" :title="x.share">{{ x.share }}</div>
              <div class="dash-sess-dur">{{ x.dur }}</div>
            </div>
            <button type="button" class="dash-sess-disconnect" :aria-label="t('sessions.disconnect_action')" :title="t('sessions.disconnect_action')" @click="disconnectSession(x)">
              <Icon name="power" :size="14" />
            </button>
          </div>
        </div>

        <div class="card">
          <div class="card-row-head">
            <div>
              <div class="card-title">{{ t('dashboard.share_usage_title') }}</div>
              <div class="card-subtitle">{{ t('dashboard.share_usage_sub') }}</div>
            </div>
            <div style="flex:1"></div>
            <RouterLink :to="{ name: 'shares' }" class="dash-outline-btn">{{ t('dashboard.manage_shares_button') }}</RouterLink>
          </div>
          <div style="padding:6px 16px 14px">
            <div v-if="!shareUsage.length" class="audit-empty">{{ emptyText('shares', t('dashboard.no_shares_configured')) }}</div>
            <RouterLink v-for="u in shareUsage" :key="u.name" :to="{ name: 'shares' }" class="dash-usage-row">
              <div class="dash-usage-head">
                <span class="dash-usage-name">{{ u.name }}</span>
                <span v-if="u.off" class="ug-badge" style="background:var(--surface3);color:var(--text3)">{{ t('shares.badge_disabled') }}</span>
                <span v-if="u.guest" class="ug-badge" style="background:var(--warn-soft);color:var(--warn-text)">{{ t('shares.badge_guest') }}</span>
                <span v-if="u.ro" class="ug-badge" style="background:var(--info-soft);color:var(--info-text)">{{ t('shares.badge_readonly') }}</span>
                <div style="flex:1"></div>
                <span v-if="u.pct !== null" class="dash-usage-text" :style="{ color: u.text }">{{ formatPercent(u.pct) }}</span>
              </div>
              <div v-if="u.pct !== null" class="dash-usage-track">
                <div class="dash-usage-fill" :style="{ width: u.pct + '%', background: u.color }"></div>
              </div>
            </RouterLink>
          </div>
        </div>
      </div>

      <div class="dash-col">
        <div class="dash-svc-card">
          <div class="card-row-head">
            <div class="card-title">{{ t('dashboard.service_health') }}</div>
          </div>
          <div class="dash-svc-grid">
            <div v-if="sambaStatus.services.smbd" class="dash-svc-tile">
              <div class="dash-svc-tile-head">
                <div class="dash-svc-dot" :style="{ background: stateColor(sambaStatus.services.smbd) }"></div>
                <div class="dash-svc-tile-name">smbd</div>
              </div>
              <div class="dash-svc-tile-state" :style="{ color: STATE_TEXT[sambaStatus.services.smbd] || 'var(--text3)' }">{{ serviceStateLabel(sambaStatus.services.smbd, t) }}</div>
              <div class="dash-svc-tile-detail">{{ t('dashboard.smbd_detail') }}</div>
              <div class="dash-svc-tile-actions">
                <button v-for="a in actionsFor(sambaStatus.services.smbd)" :key="a.label" type="button" :disabled="a.disabled" :title="a.label" :aria-label="'smbd: ' + a.label"
                        :style="{ color: actionMeta(a).color }"
                        @click="!a.disabled && confirmServiceAction('smbd', a.action)">
                  <Icon :name="actionMeta(a).icon" :size="a.action === 'stop' ? 14 : 16" />
                </button>
              </div>
            </div>
            <!-- No stop button: this page would be gone, and with it the way to start it again. -->
            <div class="dash-svc-tile">
              <div class="dash-svc-tile-head">
                <div class="dash-svc-dot" :style="{ background: STATE_COLOR.running }"></div>
                <div class="dash-svc-tile-name">sambly</div>
              </div>
              <div class="dash-svc-tile-state" :style="{ color: STATE_TEXT.running }">{{ serviceStateLabel('running', t) }}</div>
              <div class="dash-svc-tile-detail">{{ t('settings.self_panel') }}</div>
              <div class="dash-svc-tile-actions">
                <button type="button" class="dash-svc-restart" :disabled="self.restarting || !!self.config_error" @click="restartSelf">
                  <Icon name="rotate-cw" :size="14" :class="{ spin: self.restarting }" />{{ t(self.restarting ? 'settings.self_restarting' : 'settings.svc_action_restart') }}
                </button>
              </div>
            </div>
          </div>
        </div>

        <div class="card">
          <div class="card-row-head"><div class="card-title">{{ t('dashboard.quick_actions_title') }}</div></div>
          <div class="dash-quick-grid">
            <button v-for="qa in quickActions" :key="qa.id" type="button" class="dash-quick-btn" @click="qa.run">
              <Icon :name="qa.icon" :size="18" stroke="var(--brand)" />
              <span class="dash-quick-label">{{ qa.label }}</span>
            </button>
          </div>
        </div>

        <div class="card">
          <div class="card-row-head">
            <div class="card-title">{{ t('dashboard.security_audit') }}</div>
            <div style="flex:1"></div>
            <RouterLink :to="{ name: 'audit' }" class="link-btn">{{ t('dashboard.view_log') }}</RouterLink>
          </div>
          <div v-if="!auditEntries.length" class="audit-empty">{{ emptyText('entries', t('dashboard.no_audit_entries')) }}</div>
          <div v-for="rec in auditEntries" :key="rec.timestamp + rec.action" class="audit-row">
            <div class="audit-dot" :style="{ background: auditColor(rec) }"></div>
            <div style="min-width:0;flex:1">
              <div class="audit-action">{{ rec.action }}</div>
              <div class="audit-meta">{{ [rec.actor, rec.target, auditTime(rec.timestamp)].filter(Boolean).join(' · ') }}</div>
            </div>
          </div>
        </div>

        <div class="card">
          <div class="card-row-head">
            <div class="card-title">{{ t('dashboard.server') }}</div>
          </div>
          <div class="server-info">
            <div class="server-info-row">
              <div class="server-info-k">{{ t('dashboard.hostname_label') }}</div>
              <div class="server-info-v">{{ sambaStatus.server.hostname || notDetected() }}</div>
            </div>
            <div class="server-info-row">
              <div class="server-info-k">{{ t('dashboard.samba_label') }}</div>
              <div class="server-info-v">{{ sambaStatus.installed ? (sambaStatus.version || notDetected()) : notDetected() }}</div>
            </div>
            <div class="server-info-row">
              <div class="server-info-k">{{ t('dashboard.config_label') }}</div>
              <div class="server-info-v">{{ sambaStatus.config_path || notDetected() }}</div>
            </div>
            <div class="server-info-row">
              <div class="server-info-k">{{ t('dashboard.os_label') }}</div>
              <div class="server-info-v">{{ sambaStatus.server.os || notDetected() }}</div>
            </div>
            <div class="server-info-row">
              <div class="server-info-k">{{ t('dashboard.kernel_label') }}</div>
              <div class="server-info-v">{{ sambaStatus.server.kernel || notDetected() }}</div>
            </div>
            <div class="server-info-row">
              <div class="server-info-k">{{ t('dashboard.uptime_label') }}</div>
              <div class="server-info-v">{{ sambaStatus.server.uptime_seconds ? formatDuration(sambaStatus.server.uptime_seconds) : notDetected() }}</div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
