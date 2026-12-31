<script setup>
import { ref, computed, onMounted } from 'vue'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useToast } from '../toast'
import { useConfirm } from '../confirm'
import { durationSince } from '../format'
import LoadState from '../components/LoadState.vue'

const { t } = useI18n()
const { show: toast } = useToast()
const { show: confirmShow } = useConfirm()


const files = ref([])
const loading = ref(true)
const failed = ref(false)

const RW_LABEL = { RDONLY: 'R', WRONLY: 'W', RDWR: 'RW' }
const EXCLUSIVE_OPLOCKS = new Set(['EXCLUSIVE', 'BATCH'])

const rows = computed(() =>
  files.value.map((f, i) => {
    const rw = RW_LABEL[f.rw] || f.rw || '—'
    const oplock = f.oplock || 'NONE'
    const exclusive = EXCLUSIVE_OPLOCKS.has(oplock)
    const shared = oplock === 'LEVEL_II'
    return {
      key: f.pid + '-' + f.share_path + '-' + f.name + '-' + i,
      pid: f.pid,
      user: f.user,
      share: f.share,
      dir: f.share_path,
      base: f.name,
      rw,
      modeSoft: rw === 'R' ? 'var(--surface3)' : rw === 'W' ? 'var(--warn-soft)' : 'var(--brand-soft)',
      modeColor: rw === 'R' ? 'var(--text2)' : rw === 'W' ? 'var(--warn-text)' : 'var(--brand-text)',
      iconColor: rw === 'R' ? 'var(--text3)' : 'var(--brand)',
      oplock,
      lockSoft: exclusive ? 'var(--err-soft)' : shared ? 'var(--info-soft)' : 'var(--surface3)',
      lockColor: exclusive ? 'var(--err-text)' : shared ? 'var(--info-text)' : 'var(--text3)',
      exclusive,
      since: f.opened_at ? durationSince(f.opened_at) : f.opened_at_raw,
    }
  })
)

const summary = computed(() => {
  const r = rows.value
  const exclusiveCount = r.filter((x) => x.exclusive).length
  const userCount = new Set(r.map((x) => x.user)).size
  return t('openfiles.summary', { count: r.length, exclusive: exclusiveCount, users: userCount })
})

async function load() {
  loading.value = true
  try {
    const res = await api.get('/api/v1/samba/openfiles')
    files.value = res.files
    failed.value = false
  } catch (err) {
    failed.value = true
    toast(t('common.error_title'), err.message, 'err')
  } finally {
    loading.value = false
  }
}

function forceClose(row) {
  confirmShow({
    title: t('openfiles.confirm_close_title', { name: row.base }),
    body: t('openfiles.confirm_close_body', { share: row.share }),
    detail: `smbcontrol ${row.pid} close-share ${row.share}`,
    impact: t('openfiles.confirm_close_impact'),
    actionLabel: t('openfiles.close_action'),
    color: 'var(--err)',
    soft: 'var(--err-soft)',
    icon: 'x',
    dangerous: true,
    onConfirm: async () => {
      try {
        await api.post('/api/v1/samba/openfiles/close', { pid: row.pid, service: row.share })
        toast(t('openfiles.close_ok_title'), row.base, 'ok')
        load()
      } catch (err) {
        toast(t('common.error_title'), err.message, 'err')
      }
    },
  })
}

onMounted(load)
</script>

<template>
  <div style="display:flex;flex-direction:column;gap:12px">
    <div class="openfiles-note">
      <Icon name="info" :size="16" stroke="var(--text3)" />
      <div class="openfiles-note-body">{{ t('openfiles.note') }}</div>
    </div>

    <div class="card">
      <div class="openfiles-head">
        <div class="card-title">{{ t('openfiles.table_title') }}</div>
        <div class="openfiles-summary">{{ summary }}</div>
      </div>
      <div class="openfiles-table-scroll">
        <div class="openfiles-table-inner">
          <div class="openfiles-row-grid openfiles-head-row">
            <div>{{ t('openfiles.col_path') }}</div>
            <div>{{ t('openfiles.col_user') }}</div>
            <div>{{ t('openfiles.col_share') }}</div>
            <div>{{ t('openfiles.col_mode') }}</div>
            <div>{{ t('openfiles.col_lock') }}</div>
            <div>{{ t('openfiles.col_openfor') }}</div>
            <div></div>
          </div>
          <div v-for="r in rows" :key="r.key" class="openfiles-row-grid openfiles-body-row">
            <div class="openfiles-path-cell">
              <Icon name="file" :size="16" :stroke="r.iconColor" />
              <div class="openfiles-path-text">
                <div class="openfiles-path-base">{{ r.base }}</div>
                <div class="openfiles-path-dir">{{ r.dir }}</div>
              </div>
            </div>
            <div class="openfiles-user-cell">{{ r.user }}</div>
            <div class="openfiles-share-cell">{{ r.share }}</div>
            <div><span class="openfiles-mode-badge" :style="{ background: r.modeSoft, color: r.modeColor }">{{ r.rw }}</span></div>
            <div><span class="openfiles-lock-badge" :style="{ background: r.lockSoft, color: r.lockColor }">{{ r.oplock }}</span></div>
            <div class="openfiles-since">{{ r.since }}</div>
            <div>
              <button type="button" class="openfiles-close-btn" :title="t('openfiles.close_action')" @click="forceClose(r)">
                <Icon name="x" :size="14" />
              </button>
            </div>
          </div>
        </div>
      </div>
      <LoadState v-if="!rows.length && (loading || failed)" :failed="!loading" @retry="load" />
      <div v-else-if="!rows.length" class="openfiles-empty">
        <div class="openfiles-empty-title">{{ t('openfiles.empty_title') }}</div>
        <div class="openfiles-empty-sub">{{ t('openfiles.empty_sub') }}</div>
      </div>
    </div>
  </div>
</template>
