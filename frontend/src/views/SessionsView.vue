<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useToast } from '../toast'
import { useConfirm } from '../confirm'
import { useSettings } from '../settings'
import { sambaStatus, refreshSambaStatus } from '../samba'
import { useRouter } from 'vue-router'
import { durationSince } from '../format'
import LoadState from '../components/LoadState.vue'

const { t } = useI18n()
const { show: toast } = useToast()
const { show: confirmShow } = useConfirm()
const { formatDate } = useSettings()
const router = useRouter()


const sessions = ref([])
const loading = ref(true)
const failed = ref(false)

const rows = computed(() =>
  sessions.value.map((s) => {
    const isGuest = s.user === 'guest' || s.user === 'nobody' || !s.user
    const legacy = (s.protocol || '').startsWith('SMB2')
    const initials = (s.user || '?').slice(0, 2).toUpperCase()
    return {
      key: s.pid + '-' + s.share,
      pid: s.pid,
      user: s.user || t('sessions.unknown_user'),
      initials,
      avSoft: isGuest ? 'var(--warn-soft)' : 'var(--brand-soft)',
      avColor: isGuest ? 'var(--warn-text)' : 'var(--brand-text)',
      userNote: isGuest ? t('sessions.note_unauthenticated') : t('sessions.note_samba_user'),
      machine: s.machine,
      protocol: s.protocol || '—',
      protoSoft: legacy ? 'var(--warn-soft)' : 'var(--ok-soft)',
      protoColor: legacy ? 'var(--warn-text)' : 'var(--ok-text)',
      legacy,
      share: s.share,
      connectedAt: s.connected_at,
      connectedAtRaw: s.connected_at_raw,
      dur: durationSince(s.connected_at),
      network: s.network,
      netLabel: s.network === 'tailscale' ? t('sessions.network_tailscale') : s.network === 'lan' ? t('sessions.network_lan') : '—',
      netSoft: s.network === 'tailscale' ? 'var(--surface3)' : 'var(--ok-soft)',
      netColor: s.network === 'tailscale' ? 'var(--ram-text)' : 'var(--ok-text)',
    }
  })
)

const kpis = computed(() => {
  const r = rows.value
  const uniqueUsers = new Set(r.map((x) => x.user)).size
  const uniqueShares = new Set(r.map((x) => x.share)).size
  const remoteCount = r.filter((x) => x.network === 'tailscale').length
  const legacyCount = r.filter((x) => x.legacy).length
  return [
    { id: 'sessions', label: t('sessions.kpi_sessions'), value: String(r.length), sub: t('sessions.kpi_sessions_sub', { count: uniqueShares }), color: 'var(--text)' },
    { id: 'users', label: t('sessions.kpi_users'), value: String(uniqueUsers), sub: t('sessions.kpi_users_sub'), color: 'var(--text)' },
    { id: 'remote', label: t('sessions.kpi_remote'), value: String(remoteCount), sub: t('sessions.kpi_remote_sub'), color: 'var(--ram-text)' },
    { id: 'legacy', label: t('sessions.kpi_legacy'), value: String(legacyCount), sub: t('sessions.kpi_legacy_sub'), color: legacyCount ? 'var(--warn-text)' : 'var(--ok-text)' },
  ]
})

const legacyRows = computed(() => rows.value.filter((x) => x.legacy))
const emptyBody = computed(() =>
  sambaStatus.services.smbd === 'running' ? t('sessions.empty_running_body') : t('sessions.empty_stopped_body')
)

async function load() {
  loading.value = true
  try {
    const res = await api.get('/api/v1/samba/sessions')
    sessions.value = res.sessions
    failed.value = false
  } catch (err) {
    failed.value = true
    toast(t('common.error_title'), err.message, 'err')
  } finally {
    loading.value = false
  }
}

// The list says it is live. A failure is left to the next try.
const poll = setInterval(async () => {
  if (document.hidden || loading.value) return
  try {
    sessions.value = (await api.get('/api/v1/samba/sessions')).sessions
    failed.value = false
  } catch { /* shown by the sidebar */ }
}, 5000)
onUnmounted(() => clearInterval(poll))

function disconnect(row) {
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

function disconnectAll() {
  if (!rows.value.length) return
  confirmShow({
    title: t('dashboard.confirm_restart_title', { service: 'smbd' }),
    body: t('sessions.confirm_disconnectall_body'),
    detail: 'systemctl restart smbd',
    impact: t('dashboard.confirm_impact'),
    actionLabel: t('dashboard.restart'),
    color: 'var(--err)',
    soft: 'var(--err-soft)',
    icon: 'rotate-cw',
    dangerous: true,
    onConfirm: async () => {
      try {
        await api.post('/api/v1/samba/services/smbd/restart')
        toast(t('sessions.disconnectall_ok_title'), '', 'ok')
        load()
      } catch (err) {
        toast(t('common.error_title'), err.message, 'err')
      }
    },
  })
}

function goToConf() {
  router.push({ name: 'smbconf' })
}

onMounted(async () => {
  await Promise.all([load(), refreshSambaStatus().catch(() => {})])
})
</script>

<template>
  <div style="display:flex;flex-direction:column;gap:12px">
    <div class="sessions-kpis">
      <div v-for="k in kpis" :key="k.id" class="sessions-kpi-card">
        <div class="sessions-kpi-label">{{ k.label }}</div>
        <div class="sessions-kpi-value" :style="{ color: k.color }">{{ k.value }}</div>
        <div class="sessions-kpi-sub">{{ k.sub }}</div>
      </div>
    </div>

    <div class="card">
      <div class="sessions-head">
        <div class="card-title">{{ t('sessions.table_title') }}</div>
        <div class="sessions-live-dot"></div>
        <div class="sessions-live-label">{{ t('sessions.live_label') }}</div>
        <button v-if="rows.length" type="button" class="sessions-disconnectall-btn" @click="disconnectAll">{{ t('sessions.disconnectall_action') }}</button>
      </div>

      <div class="sessions-table-scroll">
        <div class="sessions-table-inner">
          <div class="sessions-row-grid sessions-head-row">
            <div>{{ t('sessions.col_user') }}</div>
            <div>{{ t('sessions.col_client') }}</div>
            <div>{{ t('sessions.col_protocol') }}</div>
            <div>{{ t('sessions.col_share') }}</div>
            <div>{{ t('sessions.col_connected') }}</div>
            <div>{{ t('sessions.col_network') }}</div>
            <div></div>
          </div>
          <div v-for="r in rows" :key="r.key" class="sessions-row-grid sessions-body-row">
            <div class="sessions-user-cell">
              <div class="sessions-avatar" :style="{ background: r.avSoft, color: r.avColor }">{{ r.initials }}</div>
              <div class="sessions-user-info">
                <div class="sessions-user-name">{{ r.user }}</div>
                <div class="sessions-user-note">{{ r.userNote }}</div>
              </div>
            </div>
            <div class="sessions-client-cell">
              <div class="sessions-client-name">{{ r.machine }}</div>
              <div class="sessions-client-pid">pid {{ r.pid }}</div>
            </div>
            <div><span class="sessions-proto-badge" :style="{ background: r.protoSoft, color: r.protoColor }">{{ r.protocol }}</span></div>
            <div class="sessions-share-cell">{{ r.share }}</div>
            <div>
              <div class="sessions-dur">{{ r.dur }}</div>
              <div class="sessions-since">{{ r.connectedAt ? t('sessions.since', { when: formatDate(r.connectedAt) }) : r.connectedAtRaw }}</div>
            </div>
            <div><span class="sessions-net-badge" :style="{ background: r.netSoft, color: r.netColor }">{{ r.netLabel }}</span></div>
            <div>
              <button type="button" class="sessions-disconnect-btn" :title="t('sessions.disconnect_action')" @click="disconnect(r)">
                <Icon name="power" :size="14" />
              </button>
            </div>
          </div>
        </div>
      </div>

      <LoadState v-if="!rows.length && (loading || failed)" :failed="!loading" @retry="load" />
      <div v-else-if="!rows.length" class="sessions-empty">
        <div class="sessions-empty-title">{{ t('sessions.empty_title') }}</div>
        <div class="sessions-empty-sub">{{ emptyBody }}</div>
      </div>
    </div>

    <div v-if="legacyRows.length" class="sessions-legacy-banner">
      <Icon name="triangle-alert" :size="18" stroke="var(--warn)" />
      <div class="sessions-legacy-body">
        <div class="sessions-legacy-title">{{ t('sessions.legacy_title', { count: legacyRows.length }) }}</div>
        <div class="sessions-legacy-sub">{{ t('sessions.legacy_body') }}</div>
      </div>
      <button type="button" class="sessions-legacy-btn" @click="goToConf">{{ t('sessions.review_config') }}</button>
    </div>
  </div>
</template>
