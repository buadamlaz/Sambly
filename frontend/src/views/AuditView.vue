<script setup>
import { ref, computed, onMounted, onUnmounted, nextTick } from 'vue'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useToast } from '../toast'
import { useSettings } from '../settings'
import LoadState from '../components/LoadState.vue'

const { t } = useI18n()
const { show: toast } = useToast()
const { raw: settingsRaw, formatDate } = useSettings()

const PAGE_SIZE_OPTIONS = [50, 100, 200]

const entries = ref([])
const loading = ref(true)
const failed = ref(false)
const filter = ref('all')
const query = ref('')
const counts = ref({ all: 0, security: 0, config: 0, files: 0, denied: 0 })
const matched = ref(0)
const per = ref(PAGE_SIZE_OPTIONS[0])
const page = ref(0) // 0-indexed
const pagerEl = ref(null)
let queryDebounce = null

const filters = computed(() =>
  ['all', 'security', 'config', 'files', 'denied'].map((id) => ({
    id,
    label: t('audit.filter_' + id),
    count: counts.value[id] || 0,
  }))
)

const auditEnabled = computed(() => settingsRaw.value.audit_enabled !== 'false')

// Category and search are now applied server-side (internal/audit.Filter)
// -- this only shapes what's already been fetched into what the table
// actually renders.
const rows = computed(() =>
  entries.value.map((e) => {
    const bad = e.result !== 'ok'
    const sec = /^(auth|guest)/.test(e.action)
    const color = bad ? 'var(--err)' : sec ? 'var(--warn)' : 'var(--ok)'
    const soft = bad ? 'var(--err-soft)' : sec ? 'var(--warn-soft)' : 'var(--ok-soft)'
    return {
      key: e.id,
      ts: formatDate(e.timestamp),
      actor: e.actor,
      actorColor: e.actor === 'system' ? 'var(--text3)' : 'var(--text)',
      action: e.action,
      // A target identical to the actor (e.g. logging in as yourself)
      // carries no information the Actor column doesn't already show --
      // an em dash instead of repeating the name avoids a pointless
      // visual duplicate in the row.
      target: e.target && e.target === e.actor ? '—' : e.target,
      ip: e.ip,
      result: e.result,
      detail: e.detail,
      color,
      soft,
    }
  })
)

const pageCount = computed(() => Math.max(1, Math.ceil(matched.value / per.value)))
const atStart = computed(() => page.value === 0)
const atEnd = computed(() => page.value >= pageCount.value - 1)
const rangeFrom = computed(() => page.value * per.value)

// The pager's window: always show the first and last page and a window around the
// current one, filling in 1/2/3 near the start or the last three near
// the end, with a "…" gap marker wherever the kept numbers aren't
// contiguous.
const pages = computed(() => {
  const pc = pageCount.value
  const cur = page.value
  const want = new Set([0, pc - 1, cur - 1, cur, cur + 1])
  if (cur <= 2) [1, 2, 3].forEach((x) => want.add(x))
  if (cur >= pc - 3) [pc - 2, pc - 3, pc - 4].forEach((x) => want.add(x))
  const nums = [...want].filter((x) => x >= 0 && x < pc).sort((a, b) => a - b)
  const out = []
  nums.forEach((x, i) => {
    if (i && x - nums[i - 1] > 1) out.push({ id: 'g' + x, gap: true })
    out.push({ id: 'p' + x, num: String(x + 1), page: x, on: x === cur })
  })
  return out
})

let request = 0 // only the last one's answer counts
async function load() {
  const mine = ++request
  loading.value = true
  try {
    const params = new URLSearchParams({
      limit: String(per.value),
      offset: String(page.value * per.value),
      category: filter.value,
    })
    const q = query.value.trim()
    if (q) params.set('q', q)

    const res = await api.get(`/api/v1/audit/recent?${params}`)
    if (mine !== request) return
    entries.value = res.entries || []
    counts.value = res.counts || counts.value
    matched.value = res.matched || 0
    failed.value = false
  } catch (e) {
    if (mine !== request) return
    failed.value = true
    toast(t('common.error_title'), e.message, 'err')
  } finally {
    if (mine === request) loading.value = false
  }
}

function pickFilter(id) {
  if (id === filter.value) return
  filter.value = id
  page.value = 0
  load()
}

function onQueryInput() {
  clearTimeout(queryDebounce)
  queryDebounce = setTimeout(() => {
    page.value = 0
    load()
  }, 300)
}

function pickPerPage(n) {
  if (n === per.value) return
  per.value = n
  page.value = 0
  // A bigger page makes the table taller -- scroll down to the pager's
  // new position so picking 100/200 doesn't just leave the view sitting
  // wherever it happened to be.
  load().then(() => nextTick(() => pagerEl.value?.scrollIntoView({ behavior: window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth', block: 'end' })))
}

function goToPage(p) {
  const clamped = Math.max(0, Math.min(pageCount.value - 1, p))
  if (clamped === page.value) return
  page.value = clamped
  load()
}
function prevPage() {
  if (!atStart.value) goToPage(page.value - 1)
}
function nextPage() {
  if (!atEnd.value) goToPage(page.value + 1)
}

function exportCsv() {
  const params = new URLSearchParams({ category: filter.value })
  const q = query.value.trim()
  if (q) params.set('q', q)
  window.location.href = `/api/v1/audit/export?${params}`
}

onMounted(load)
onUnmounted(() => clearTimeout(queryDebounce))
</script>

<template>
  <div style="display:flex;flex-direction:column;gap:12px">
    <div class="auditlog-banner">
      <div class="auditlog-banner-icon" :style="{ background: auditEnabled ? 'var(--ok-soft)' : 'var(--warn-soft)', color: auditEnabled ? 'var(--ok)' : 'var(--warn)' }">
        <Icon name="shield-check" :size="18" />
      </div>
      <div class="auditlog-banner-body">
        <div class="auditlog-banner-title">{{ t(auditEnabled ? 'audit.banner_enabled_title' : 'audit.banner_disabled_title') }}</div>
        <div class="auditlog-banner-sub">{{ t(auditEnabled ? 'audit.banner_enabled_body' : 'audit.banner_disabled_body') }}</div>
      </div>
      <button type="button" class="auditlog-export-btn" @click="exportCsv">{{ t('audit.export_csv') }}</button>
    </div>

    <div class="auditlog-toolbar">
      <div class="auditlog-filters">
        <button
          v-for="f in filters"
          :key="f.id"
          type="button"
          class="auditlog-filter-btn"
          :class="{ active: filter === f.id }"
          :aria-pressed="filter === f.id"
          @click="pickFilter(f.id)"
        >
          {{ f.label }} <span class="auditlog-filter-count">{{ f.count }}</span>
        </button>
      </div>
      <div class="auditlog-search">
        <Icon name="search" :size="14" stroke="var(--text3)" />
        <input v-model="query" :aria-label="t('audit.search_placeholder')" @input="onQueryInput" type="text" :placeholder="t('audit.search_placeholder')">
      </div>
    </div>

    <div class="card">
      <div class="auditlog-table-scroll">
        <div class="auditlog-table-inner">
          <div class="auditlog-row-grid auditlog-head">
            <div>{{ t('audit.col_timestamp') }}</div>
            <div>{{ t('audit.col_actor') }}</div>
            <div>{{ t('audit.col_action') }}</div>
            <div>{{ t('audit.col_target') }}</div>
            <div>{{ t('audit.col_source') }}</div>
            <div>{{ t('audit.col_result') }}</div>
          </div>
          <div v-for="r in rows" :key="r.key" class="auditlog-body-row">
            <div class="auditlog-row-grid auditlog-cells">
              <div class="auditlog-cell-ts">{{ r.ts }}</div>
              <div class="auditlog-cell-actor" :style="{ color: r.actorColor }">{{ r.actor }}</div>
              <div class="auditlog-cell-action">
                <span class="auditlog-action-dot" :style="{ background: r.color }"></span>
                <span class="auditlog-action-text" :title="r.action">{{ r.action }}</span>
              </div>
              <div class="auditlog-cell-target" :title="r.target">{{ r.target }}</div>
              <div class="auditlog-cell-ip">{{ r.ip }}</div>
              <div><span class="auditlog-result-badge" :style="{ background: r.soft, color: r.color.replace(')', '-text)') }">{{ t('audit.result_' + r.result) }}</span></div>
            </div>
            <div v-if="r.detail" class="auditlog-detail-row">
              <span class="auditlog-detail-text" :title="r.detail">{{ r.detail }}</span>
            </div>
          </div>
        </div>
      </div>
      <LoadState v-if="!rows.length && (loading || failed)" :failed="!loading" @retry="load" />
      <div v-else-if="!rows.length" class="auditlog-empty">
        <div class="auditlog-empty-title">{{ t('audit.empty_title') }}</div>
        <div class="auditlog-empty-sub">{{ t('audit.empty_sub') }}</div>
      </div>
      <div v-if="matched" ref="pagerEl" class="auditlog-pager">
        <div class="auditlog-pager-range">{{ t('audit.pager_range', { from: String(rangeFrom + 1), to: String(Math.min(matched, rangeFrom + per)), total: String(matched) }) }}</div>
        <div class="auditlog-pager-rows">
          <span class="auditlog-pager-rows-label">{{ t('audit.pager_rows_label') }}</span>
          <div class="auditlog-pager-rows-group">
            <button
              v-for="n in PAGE_SIZE_OPTIONS"
              :key="n"
              type="button"
              class="auditlog-pager-rows-btn"
              :class="{ active: per === n }" :aria-pressed="per === n"
              @click="pickPerPage(n)"
            >{{ n }}</button>
          </div>
        </div>
        <div style="flex:1"></div>
        <div class="auditlog-pager-nav">
          <button type="button" class="auditlog-pager-arrow" :disabled="atStart" :title="t('audit.pager_prev')" @click="prevPage">
            <Icon name="chevron-left" :size="14" />
          </button>
          <template v-for="pg in pages" :key="pg.id">
            <span v-if="pg.gap" class="auditlog-pager-gap">…</span>
            <button v-else type="button" class="auditlog-pager-page" :class="{ on: pg.on }" :aria-current="pg.on ? 'page' : null" @click="goToPage(pg.page)">{{ pg.num }}</button>
          </template>
          <button type="button" class="auditlog-pager-arrow" :disabled="atEnd" :title="t('audit.pager_next')" @click="nextPage">
            <Icon name="chevron-right" :size="14" />
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
