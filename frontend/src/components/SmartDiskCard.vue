<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useSettings } from '../settings'
import { formatSize } from '../format'

// The Monitoring screen's "Disk health" card -- real S.M.A.R.T. data via
// GET /api/v1/samba/smart (internal/samba.SMARTSampler), which refreshes
// itself every 30 minutes server-side; this component fetches once on
// mount and only re-polls (briefly) while the very first server-side scan
// is still in flight.
//
// Layout: a selector dropdown and a two-column body (a fixed facts panel +
// a flexible attribute table). The attribute table itself was simplified
// from a 6-column ID/Attribute/Value/Worst/Thr/Raw
// shape down to just Attribute/Value after reviewing real production
// data -- the extra columns carried smartctl-internal detail (a
// vendor-normalized 0-253 health score, its own worst/threshold) that
// didn't earn their place at a glance. "Value" is always the real,
// human-meaningful reading for either protocol, never a fabricated one.
const { t } = useI18n()
const { formatDate } = useSettings()

// The attribute table (right) is capped to the facts panel's (left) own
// rendered height, measured live via ResizeObserver rather than a guessed
// pixel constant -- a short attribute list shows no scrollbar at all
// (fills, at most, exactly the left column's height), a long one scrolls
// only past that point.
const leftRef = ref(null)
const leftHeight = ref(null)
let leftObserver = null

const loading = ref(true)
const installed = ref(true)
const devices = ref([])
const scannedAt = ref(null)
const selectedDevice = ref('')
const menuOpen = ref(false)

let pollTimer = null
let pollAttempts = 0
const MAX_POLL_ATTEMPTS = 20 // ~80s of polling at 4s apart, then give up quietly

async function load() {
  try {
    const res = await api.get('/api/v1/samba/smart')
    loading.value = !!res.loading
    installed.value = res.reason !== 'smartctl_not_installed'
    devices.value = res.devices || []
    scannedAt.value = res.scanned_at || null
    if (!devices.value.some((d) => d.device === selectedDevice.value)) {
      const first = devices.value.find((d) => d.health === 'FAILED')
        || devices.value.find((d) => d.status === 'available') || devices.value[0]
      selectedDevice.value = first ? first.device : ''
    }
  } catch (err) {
    // Informational only -- leave the last known state on screen rather
    // than flashing an error into a monitoring widget.
  }
}

function schedulePoll() {
  if (pollTimer) return
  pollTimer = setInterval(async () => {
    pollAttempts++
    await load()
    if (!loading.value || pollAttempts >= MAX_POLL_ATTEMPTS) {
      clearInterval(pollTimer)
      pollTimer = null
    }
  }, 4000)
}

function pick(device) {
  menuOpen.value = false
  selectedDevice.value = device
}

function onOutsideClick(e) {
  if (menuOpen.value && !e.target.closest('.smart-selector')) menuOpen.value = false
}

onMounted(async () => {
  document.addEventListener('click', onOutsideClick)
  if (typeof ResizeObserver !== 'undefined') {
    leftObserver = new ResizeObserver((entries) => {
      // getBoundingClientRect(), not entry.contentRect -- contentRect
      // excludes smart-left's own padding, which previously made the
      // right column's capped height come up short of the left column's
      // real bottom edge by exactly that padding, leaving their bottoms
      // visibly uneven.
      for (const entry of entries) leftHeight.value = entry.target.getBoundingClientRect().height
    })
  }
  await load()
  if (loading.value) schedulePoll()
})
onUnmounted(() => {
  document.removeEventListener('click', onOutsideClick)
  if (pollTimer) clearInterval(pollTimer)
  if (leftObserver) leftObserver.disconnect()
})

function observeLeft(el) {
  if (leftObserver) leftObserver.disconnect()
  if (el && leftObserver) leftObserver.observe(el)
  leftRef.value = el
}

const current = computed(() => devices.value.find((d) => d.device === selectedDevice.value) || null)

// Green/amber/red -- amber covers every state that isn't a clean pass or
// a clean fail (unavailable, error, or an unknown health value), matching
// the design's own dot semantics (ok/warn/err). A disk that simply has no
// S.M.A.R.T. (virtual disks, many USB bridges) is neutral grey instead:
// there is nothing wrong with it and nothing for the admin to act on.
function toneOf(d) {
  if (!d) return { dot: 'var(--text3)', soft: 'var(--surface3)' }
  if (d.status === 'unsupported') return { dot: 'var(--text3)', soft: 'var(--surface3)' }
  if (d.status === 'available' && d.health === 'PASSED') return { dot: 'var(--ok)', text: 'var(--ok-text)', soft: 'var(--ok-soft)' }
  if (d.status === 'available' && d.health === 'FAILED') return { dot: 'var(--err)', text: 'var(--err-text)', soft: 'var(--err-soft)' }
  return { dot: 'var(--warn)', text: 'var(--warn-text)', soft: 'var(--warn-soft)' }
}

function statusLabel(d) {
  if (!d) return ''
  if (d.status === 'unsupported') return t('monitoring.smart_status_not_supported')
  if (d.status === 'available' && d.health === 'PASSED') return t('monitoring.smart_status_healthy')
  if (d.status === 'available' && d.health === 'FAILED') return t('monitoring.smart_status_failing')
  return t('monitoring.smart_status_attention')
}

function driveKindLabel(kind) {
  switch (kind) {
    case 'ssd':
      return t('monitoring.smart_drivekind_ssd')
    case 'hdd':
      return t('monitoring.smart_drivekind_hdd')
    case 'nvme':
      return t('monitoring.smart_drivekind_nvme')
    default:
      return ''
  }
}

function selectorSub(d) {
  const parts = []
  if (d.capacity_bytes) parts.push(formatSize(d.capacity_bytes))
  const kind = driveKindLabel(d.drive_kind)
  if (kind) parts.push(kind)
  if (d.temperature_c != null) parts.push(`${d.temperature_c}°C`)
  return parts.join(' · ')
}

const statusMessage = computed(() => {
  const d = current.value
  if (!d) return ''
  switch (d.status) {
    case 'unsupported':
      return t('monitoring.smart_status_unsupported')
    case 'unavailable':
      return t('monitoring.smart_status_unavailable')
    case 'error':
      return t('monitoring.smart_status_error')
    default:
      return ''
  }
})
// Nothing but that message to show: one line instead of the whole card.
const readable = computed(() => current.value?.status === 'available')
const aboutDisk = computed(() => {
  const d = current.value
  return d ? [d.model, selectorSub(d)].filter(Boolean).join(' · ') || d.device : ''
})
const healthFailedWarning = computed(() => current.value?.status === 'available' && current.value?.health === 'FAILED')

// A disk need not report everything; what it leaves out is left out here too.
const io = computed(() => {
  const d = current.value
  if (!d) return []
  return [
    {
      key: 'read', bytes: d.total_read_bytes, label: t('monitoring.smart_tile_read'), value: formatSize(d.total_read_bytes), color: 'var(--info)',
      icon: 'arrow-down-to-line',
    },
    {
      key: 'written', bytes: d.total_written_bytes, label: t('monitoring.smart_tile_written'), value: formatSize(d.total_written_bytes), color: 'var(--brand)',
      icon: 'arrow-up-from-line',
    },
  ].filter((tile) => tile.bytes != null)
})

const facts = computed(() => {
  const d = current.value
  if (!d) return []
  return [
    { key: 'temp', label: t('monitoring.smart_fact_temperature'), value: d.temperature_c != null && `${d.temperature_c} °C`, danger: d.temperature_c != null && d.temperature_c >= 50 },
    { key: 'poweron', label: t('monitoring.smart_fact_poweron'), value: d.power_on_hours != null && `${d.power_on_hours} ${t('monitoring.smart_hours_unit')}` },
    { key: 'capacity', label: t('monitoring.smart_fact_capacity'), value: d.capacity_bytes && formatSize(d.capacity_bytes) },
    { key: 'interface', label: t('monitoring.smart_fact_interface'), value: d.interface },
    { key: 'firmware', label: t('monitoring.smart_fact_firmware'), value: d.firmware_version },
    { key: 'serial', label: t('monitoring.smart_fact_serial'), value: d.serial },
  ].filter((f) => f.value)
})

// A simplified two-column view (Attribute/Value) without the
// ID/Worst/Thr columns: they are smartctl-internal detail a glance-level
// card doesn't need. "Value" here is always the real,
// human-meaningful reading -- smartctl's own raw string for a SATA/ATA
// attribute (e.g. "33864" hours, not that attribute's separate 0-253
// normalized health column), or the real field value for an NVMe log
// entry -- never a fabricated number for a protocol that doesn't report
// something.
const NVME_FIELDS = [
  ['critical_warning', 'critical_warning', true],
  ['percentage_used', 'percentage_used', false],
  ['available_spare', 'available_spare', false],
  ['available_spare_threshold', 'available_spare_threshold', false],
  ['data_units_read', 'data_units_read', false],
  ['data_units_written', 'data_units_written', false],
  ['host_reads', 'host_reads', false],
  ['host_writes', 'host_writes', false],
  ['unsafe_shutdowns', 'unsafe_shutdowns', false],
  ['media_errors', 'media_errors', true],
  ['num_err_log_entries', 'num_err_log_entries', true],
]

const attrRows = computed(() => {
  const d = current.value
  if (!d) return []
  if (d.nvme) {
    return NVME_FIELDS.filter(([, key]) => d.nvme[key] != null).map(([name, key, dangerIfPositive]) => ({
      key: name, name, value: String(d.nvme[key]), danger: dangerIfPositive && Number(d.nvme[key]) > 0,
    }))
  }
  if (d.attributes) {
    return d.attributes.map((a) => ({
      key: `${a.id}-${a.name}`, name: a.name, value: a.raw, danger: !!a.when_failed,
    }))
  }
  return []
})
</script>

<template>
  <div class="card smart-card">
    <div class="card-row-head">
      <div class="card-title">{{ t('monitoring.disk_health_title') }}</div>
      <span class="mon-mono-tag">S.M.A.R.T.</span>
      <div style="flex:1"></div>
      <span v-if="scannedAt" class="smart-scanned-at">{{ t('monitoring.smart_scanned_at', { time: formatDate(scannedAt) }) }}</span>

      <div v-if="!loading && installed && devices.length" class="smart-selector">
        <button type="button" class="smart-selector-trigger" :class="{ open: menuOpen }" @click.stop="menuOpen = !menuOpen">
          <span class="smart-dot" :style="{ background: toneOf(current).dot }"></span>
          <span class="smart-selector-dev">{{ current?.device }}</span>
          <span class="smart-selector-model">{{ current?.model }}</span>
          <Icon name="chevron-down" :size="12" class="smart-selector-caret" />
        </button>
        <div v-if="menuOpen" class="smart-selector-menu">
          <button type="button" v-for="d in devices" :key="d.device" class="smart-selector-item" :class="{ active: d.device === selectedDevice }" @click="pick(d.device)">
            <span class="smart-dot" :style="{ background: toneOf(d).dot }"></span>
            <div class="smart-selector-item-body">
              <div class="smart-selector-item-top">
                <span class="smart-selector-item-dev" :style="{ color: d.device === selectedDevice ? 'var(--brand-text)' : 'var(--text)' }">{{ d.device }}</span>
                <span class="smart-selector-item-model">{{ d.model }}</span>
              </div>
              <div class="smart-selector-item-sub">{{ selectorSub(d) }}</div>
            </div>
            <span class="smart-selector-item-status" :style="{ color: toneOf(d).text }">{{ statusLabel(d) }}</span>
          </button>
        </div>
      </div>
    </div>

    <div v-if="loading" class="mon-placeholder-body">
      <p>{{ t('monitoring.smart_loading') }}</p>
    </div>

    <div v-else-if="!installed" class="mon-placeholder-body">
      <Icon name="hard-drive" :size="32" stroke="var(--text3)" />
      <p>{{ t('monitoring.smart_not_installed') }}</p>
    </div>

    <div v-else-if="!devices.length" class="mon-placeholder-body">
      <p>{{ t('monitoring.smart_no_devices') }}</p>
    </div>

    <div v-else-if="!readable" class="smart-none">
      <span class="smart-none-icon" :style="{ background: toneOf(current).soft, color: toneOf(current).dot }"><Icon name="hard-drive" :size="17" /></span>
      <div class="smart-none-text">
        <div class="smart-none-title">{{ statusMessage }}</div>
        <div class="smart-none-sub">{{ aboutDisk }}</div>
      </div>
    </div>

    <template v-else>
      <p v-if="healthFailedWarning" class="smart-status-note smart-status-note-danger">{{ t('monitoring.smart_health_failed_warning') }}</p>

      <div class="smart-body" :class="{ single: !attrRows.length }">
        <div class="smart-left" :ref="observeLeft">
          <div style="display:flex;flex-direction:column;gap:8px">
            <div class="smart-health-head">
              <span class="smart-health-label">{{ t('monitoring.disk_health_title') }}</span>
              <span class="smart-health-pill" :style="{ background: toneOf(current).soft, color: toneOf(current).text }">
                <span class="smart-health-pill-dot" :style="{ background: toneOf(current).dot }"></span>{{ statusLabel(current) }}
              </span>
            </div>
            <div v-if="current.health_percent != null" class="smart-health-row">
              <span class="smart-health-value" :style="{ color: toneOf(current).text }">{{ current.health_percent }}</span>
              <span class="smart-health-unit" :style="{ color: toneOf(current).text }">%</span>
              <span style="flex:1"></span>
              <span class="smart-health-overall">{{ current.health }}</span>
            </div>
            <div v-if="current.health_percent != null" class="smart-health-bar">
              <div class="smart-health-bar-fill" :style="{ width: current.health_percent + '%', background: toneOf(current).dot }"></div>
            </div>
          </div>

          <div v-if="io.length" class="smart-io-grid">
            <div v-for="tile in io" :key="tile.key" class="smart-io-tile">
              <div class="smart-io-head" :style="{ color: tile.color }">
                <Icon :name="tile.icon" :size="14" />
                <span class="smart-io-label">{{ tile.label }}</span>
              </div>
              <div class="smart-io-value">{{ tile.value }}</div>
              <span class="smart-io-lifetime">{{ t('monitoring.smart_io_lifetime') }}</span>
            </div>
          </div>

          <div class="smart-facts">
            <div v-for="f in facts" :key="f.key" class="smart-fact-row">
              <span class="smart-fact-key">{{ f.label }}</span>
              <span class="smart-fact-value" :style="{ color: f.danger ? 'var(--warn-text)' : 'var(--text)' }">{{ f.value }}</span>
            </div>
          </div>
        </div>

        <div v-if="attrRows.length" class="smart-right" :style="{ maxHeight: leftHeight ? leftHeight + 'px' : null }">
          <div class="smart-attr-head">
            <div>{{ t('monitoring.smart_col_attribute') }}</div>
            <div>{{ t('monitoring.smart_col_value') }}</div>
          </div>
          <div class="smart-attr-body">
            <div v-for="row in attrRows" :key="row.key" class="smart-attr-row">
              <div class="smart-attr-name" :class="{ danger: row.danger }">{{ row.name }}</div>
              <div class="smart-attr-value" :class="{ danger: row.danger }">{{ row.value }}</div>
            </div>
          </div>
        </div>
      </div>
    </template>
  </div>
</template>
