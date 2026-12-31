<script setup>
import { ref, computed, onMounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useSettings } from '../settings'
import { useToast } from '../toast'
import { useConfirm } from '../confirm'
import { sambaStatus, refreshSambaStatus } from '../samba'
import { once } from '../busy'
import { formatPercent } from '../format'
import Toggle from '../components/Toggle.vue'
import LoadState from '../components/LoadState.vue'
import ShareWizard from '../components/ShareWizard.vue'

const { t } = useI18n()
const { diskLevel } = useSettings()
const { show: toast } = useToast()
const { show: confirmShow } = useConfirm()
const route = useRoute()
const router = useRouter()

const shares = ref([])
const others = ref([]) // shares that aren't in smb.conf itself
const users = ref([])
const groups = ref([])
const query = ref('')
const filter = ref('all')
const wizardOpen = ref(false)
const wizardEditShare = ref(null)

const counts = computed(() => ({
  all: shares.value.length,
  enabled: shares.value.filter((s) => s.enabled).length,
  guest: shares.value.filter((s) => s.guest).length,
  hidden: shares.value.filter((s) => !s.browseable).length,
}))
const filters = computed(() => [
  { id: 'all', label: t('shares.filter_all'), count: counts.value.all },
  { id: 'enabled', label: t('shares.filter_enabled'), count: counts.value.enabled },
  { id: 'guest', label: t('shares.filter_guest'), count: counts.value.guest },
  { id: 'hidden', label: t('shares.filter_hidden'), count: counts.value.hidden },
])

const filteredShares = computed(() => {
  const q = query.value.trim().toLowerCase()
  return shares.value.filter((s) => {
    if (filter.value === 'enabled' && !s.enabled) return false
    if (filter.value === 'guest' && !s.guest) return false
    if (filter.value === 'hidden' && s.browseable) return false
    return !q || s.name.toLowerCase().includes(q) || s.path.toLowerCase().includes(q)
  })
})

function usageBarColor(pct) {
  const level = diskLevel(pct)
  return level ? `var(--${level})` : 'var(--brand)'
}
function usageTextColor(pct) {
  return `var(--${diskLevel(pct) || 'brand'}-text)`
}
function principals(share) {
  return (share.valid_users || []).map((v) =>
    v.startsWith('@')
      ? { key: v, label: v, soft: 'var(--surface3)', color: 'var(--ram-text)' }
      : { key: v, label: v, soft: 'var(--brand-soft)', color: 'var(--brand-text)' }
  )
}

const state = ref('loading')
async function load() {
  try {
    const [sharesData, usersData, groupsData] = await Promise.all([
      api.get('/api/v1/samba/shares'),
      api.get('/api/v1/samba/users'),
      api.get('/api/v1/samba/groups'),
      refreshSambaStatus(),
    ])
    shares.value = sharesData.shares || []
    others.value = sharesData.others || []
    users.value = usersData.users || []
    groups.value = (groupsData.groups || []).map((g) => ({ ...g, members: g.members || [] }))
    state.value = 'ready'
  } catch (err) {
    if (state.value !== 'ready') state.value = 'failed'
    toast(t('common.error_title'), err.message, 'err')
  }
}
onMounted(async () => {
  await load()
  // Dashboard's "Create a share" quick action links here with ?new=1
  // instead of duplicating the wizard on the Dashboard itself.
  if (route.query.new === '1') {
    openCreateWizard()
    router.replace({ query: {} })
  }
})

const toggleShare = once(async (share) => {
  const next = !share.enabled
  try {
    const res = await api.post(`/api/v1/samba/shares/${encodeURIComponent(share.name)}/${next ? 'enable' : 'disable'}`)
    Object.assign(share, res)
    toast(next ? t('shares.enabled_toast') : t('shares.disabled_toast'), share.name, next ? 'ok' : 'warn')
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
})

function openCreateWizard() {
  wizardEditShare.value = null
  wizardOpen.value = true
}
// Always from the present version: the list may be old, and then the save
// would be refused.
async function openEditWizard(share) {
  await load()
  share = shares.value.find((s) => s.name === share.name)
  if (!share) {
    toast(t('common.error_title'), t('errors.share_not_found'), 'err')
    return
  }

  wizardEditShare.value = share
  wizardOpen.value = true
}
function onWizardSaved(saved) {
  const i = shares.value.findIndex((s) => s.name.toLowerCase() === saved.name.toLowerCase())
  if (i >= 0) shares.value[i] = saved
  else shares.value.push(saved)
  wizardOpen.value = false
  toast(wizardEditShare.value ? t('shares.updated_toast') : t('shares.created_toast'), saved.name, 'ok')
  if (saved.inside) toast(saved.name, t('shares.inside_note', { name: saved.inside }), 'warn')
  if (saved.reopen) toast(saved.name, t('shares.reopen_note'), 'info')
  if (saved.root_untouched) toast(saved.name, t('shares.folder_kept'), 'info')
  wizardEditShare.value = null
}

function confirmDeleteShare(share) {
  confirmShow({
    title: t('shares.confirm_delete_title', { name: share.name }),
    body: t('shares.confirm_delete_body'),
    detail: `[${share.name}]`,
    actionLabel: t('shares.delete_button'),
    color: 'var(--err)', soft: 'var(--err-soft)', icon: 'trash-2',
    dangerous: true,
    onConfirm: async () => {
      try {
        await api.del(`/api/v1/samba/shares/${encodeURIComponent(share.name)}`)
        shares.value = shares.value.filter((s) => s.name !== share.name)
        toast(t('shares.deleted_toast'), share.name, 'warn')
      } catch (err) {
        toast(t('common.error_title'), err.message, 'err')
      }
    },
  })
}

function browseShare(share) {
  router.push({ path: '/files', query: { path: share.path } })
}

const existingNames = computed(() => [...shares.value.map((s) => s.name), ...others.value].map((n) => n.toLowerCase()))
</script>

<template>
  <div class="ug-toolbar">
    <div class="chip-group">
      <button v-for="f in filters" :key="f.id" type="button" :class="{ active: filter === f.id }" :aria-pressed="filter === f.id" @click="filter = f.id">
        {{ f.label }} {{ f.count }}
      </button>
    </div>
    <div class="ug-search">
      <Icon name="search" :size="14" stroke="var(--text3)" />
      <input v-model="query" type="text" :aria-label="t('shares.filter_placeholder')" :placeholder="t('shares.filter_placeholder')">
    </div>
    <div style="flex:1"></div>
    <button type="button" class="btn btn-primary" @click="openCreateWizard">
      <Icon name="plus" :size="16" stroke="var(--on-brand)" />
      <span>{{ t('shares.create_button') }}</span>
    </button>
  </div>

  <div v-if="others.length" class="openfiles-note" style="margin-bottom:12px">
    <Icon name="info" :size="16" stroke="var(--text3)" />
    <div class="openfiles-note-body">{{ t('shares.others_note', { names: others.join(', ') }) }}</div>
  </div>

  <div v-if="state !== 'ready'" class="card"><LoadState :failed="state === 'failed'" @retry="load" /></div>
  <div v-else-if="!filteredShares.length" class="shr-empty">
    <div class="shr-empty-title">{{ shares.length ? t('shares.empty_filtered_title') : t('shares.empty_title') }}</div>
    <div class="shr-empty-body">{{ shares.length ? t('shares.empty_filtered_body') : t('shares.empty_body') }}</div>
  </div>

  <div v-else class="shr-grid">
    <div v-for="share in filteredShares" :key="share.name" class="shr-card" :class="{ risky: share.guest && !share.read_only }">
      <div class="shr-card-head">
        <div class="shr-icon" :style="{ background: share.enabled ? 'var(--brand-soft)' : 'var(--surface3)', color: share.enabled ? 'var(--brand)' : 'var(--text3)' }">
          <Icon name="folder" :size="18" />
        </div>
        <div style="flex:1;min-width:0">
          <div class="shr-name-row">
            <span class="shr-name">{{ share.name }}</span>
            <span v-if="!share.enabled" class="ug-badge" style="background:var(--surface3);color:var(--text3)">{{ t('shares.badge_disabled') }}</span>
            <span v-if="share.guest" class="ug-badge" style="background:var(--warn-soft);color:var(--warn-text)">{{ t('shares.badge_guest') }}</span>
            <span v-if="share.read_only" class="ug-badge" style="background:var(--info-soft);color:var(--info-text)">{{ t('shares.badge_readonly') }}</span>
            <span v-if="!share.browseable" class="ug-badge" style="background:var(--surface3);color:var(--text2)">{{ t('shares.badge_hidden') }}</span>
          </div>
          <div class="shr-path">{{ share.path }}</div>
        </div>
        <Toggle :on="share.enabled" :label="share.name" :title="share.enabled ? t('shares.disable_title') : t('shares.enable_title')" @click="toggleShare(share)" />
      </div>

      <div v-if="share.comment" class="shr-desc">{{ share.comment }}</div>

      <div class="shr-body">
        <div v-if="share.disk_used_percent !== null && share.disk_used_percent !== undefined">
          <div class="shr-usage-head">
            <span>{{ t('shares.disk_usage_label') }}</span>
            <div style="flex:1"></div>
            <span class="shr-usage-pct" :style="{ color: usageTextColor(share.disk_used_percent) }">{{ formatPercent(share.disk_used_percent) }}</span>
          </div>
          <div class="shr-usage-track">
            <div class="shr-usage-fill" :style="{ width: share.disk_used_percent + '%', background: usageBarColor(share.disk_used_percent) }"></div>
          </div>
        </div>
        <div class="shr-principals">
          <span v-for="p in principals(share)" :key="p.key" class="shr-principal" :style="{ background: p.soft, color: p.color }">{{ p.label }}</span>
          <span v-if="!principals(share).length && !share.guest" class="shr-noaccess">{{ t('shares.no_access_badge') }}</span>
        </div>
        <div class="shr-mode">
          <span>{{ t('shares.mode_label') }} {{ share.mode }}</span>
        </div>
      </div>

      <div class="shr-footer">
        <button type="button" class="shr-footer-btn" @click="browseShare(share)">{{ t('shares.browse_button') }}</button>
        <button type="button" class="shr-footer-btn danger" @click="confirmDeleteShare(share)">{{ t('shares.delete_button') }}</button>
        <button type="button" class="shr-footer-btn primary" @click="openEditWizard(share)">{{ t('shares.edit_button') }}</button>
      </div>
    </div>
  </div>

  <ShareWizard
    v-if="wizardOpen"
    :edit-share="wizardEditShare"
    :users="users"
    :groups="groups"
    :existing-names="existingNames"
    :allowed-dirs="sambaStatus.allowed_dirs"
    @close="wizardOpen = false; wizardEditShare = null"
    @saved="onWizardSaved"
  />
</template>
