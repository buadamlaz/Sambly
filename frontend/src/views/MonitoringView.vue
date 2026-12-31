<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { useRoute } from 'vue-router'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useSettings } from '../settings'
import { formatPercent, formatRate, formatSize } from '../format'
import SmartDiskCard from '../components/SmartDiskCard.vue'

const { t } = useI18n()
const { diskLevel } = useSettings()

// Layout: (range bar +
// 6-card metric grid + Disk health + a lower row). Network, CPU, Memory,
// Disk I/O, Sessions, and Temperature are all wired to real data
// (internal/samba/nettraffic.go and internal/hostmetrics via
// GET /api/v1/samba/network and GET /api/v1/samba/hostmetrics); the Disk
// health card is SmartDiskCard.vue (internal/samba/smart.go). Volumes is
// wired to GET /api/v1/samba/volumes. Top talkers was dropped rather than
// wired up or shown as a placeholder: Samba/the kernel expose no reliable
// per-client bandwidth attribution, so there is
// no honest way to fill it in -- a full-width Volumes card stands there
// instead.
//
// The design later dropped the static per-card description line entirely
// in favor of a hover crosshair (vertical dashed guide + a marker dot on
// the line + a floating value/time tooltip) -- ported below for all 6
// cards; Temperature's hover shows all 3 categories at once, matching the
// design's own multi-series tooltip.
const RANGES = [
  { id: 'live', minutes: 1 },
  { id: '5m', minutes: 5 },
  { id: '10m', minutes: 10 },
  { id: '30m', minutes: 30 },
  { id: '1h', minutes: 60 },
]
const selectedRange = ref('live')

const CHART_W = 300
const CHART_H = 88

// Matches both samplers' real tick interval (samba.NewTrafficSampler and
// hostmetrics.NewSampler are both constructed with 2*time.Second in
// cmd/sambly/main.go) -- used only to label a hovered point's age ("-6 s").
const TICK_SECONDS = 2

const netHistory = ref([]) // combined (rx+tx) bytes/sec for the selected range, oldest first
const netNow = ref(0)
const netError = ref('')

const host = ref({
  cpu: { now_percent: 0, peak_percent: 0, avg_percent: 0, history: [] },
  memory: { now_percent: 0, peak_percent: 0, avg_percent: 0, history: [] },
  disk_io: { now_bps: 0, peak_bps: 0, avg_bps: 0, history: [] },
  sessions: { now: 0, peak: 0, avg: 0, history: [] },
  temperatures: { cpu: { available: false }, chipset: { available: false }, main_disk: { available: false } },
})

const volumes = ref([])
const volumesCard = ref(null)
const route = useRoute()

let pollTimer = null

async function loadNetwork() {
  const opt = RANGES.find((r) => r.id === selectedRange.value) || RANGES[2]
  try {
    const res = await api.get(`/api/v1/samba/network?minutes=${opt.minutes}`)
    netNow.value = (res.now_rx_bps || 0) + (res.now_tx_bps || 0)
    netHistory.value = (res.history || []).map((p) => (p.rx_bps || 0) + (p.tx_bps || 0))
    netError.value = res.sampler_error || ''
  } catch (err) {
    // the last known values stay on screen, but no longer as live ones
    netError.value = err.message
  }
}

async function loadHostMetrics() {
  const opt = RANGES.find((r) => r.id === selectedRange.value) || RANGES[2]
  try {
    host.value = await api.get(`/api/v1/samba/hostmetrics?minutes=${opt.minutes}`)
  } catch (err) {
    // informational only -- leave the last known values on screen
  }
}

async function loadVolumes() {
  try {
    const res = await api.get('/api/v1/samba/volumes')
    volumes.value = res.volumes || []
  } catch (err) {
    // informational only -- leave the last known list on screen
  }
}

function loadAll() {
  loadNetwork()
  loadHostMetrics()
}

function pickRange(id) {
  if (id === selectedRange.value) return
  selectedRange.value = id
  loadAll()
}

// Splits a formatted rate ("10.5 MB/s") into a big number and a small
// trailing unit, matching the design's two-size headline typography.
function splitRate(bytesPerSec) {
  const s = formatRate(bytesPerSec)
  const i = s.indexOf(' ')
  return i === -1 ? { num: s, unit: '' } : { num: s.slice(0, i), unit: s.slice(i + 1) }
}

// fracToY maps a 0-1 fraction of a value's position within its scale/range
// to the same inset pixel y both spark-path functions below draw the line
// at (3px inset top and bottom so the line's own stroke isn't visually
// clipped at the chart's edges). Shared by the line-drawing code AND the
// hover dot's position (see chartHover/tempHover) so the two can never
// drift out of sync with each other again -- they were computed by two
// independently-written formulas before, which is exactly why the hover
// dot used to land slightly off the actual line.
function fracToY(frac, h) {
  return h - (frac * (h - 6) + 3)
}

// fixedMax pins the vertical scale (e.g. 100 for a percent chart) instead
// of auto-scaling to the highest point seen -- matches the design's own
// `mk(...)` helper, which passes a fixed max for CPU/Memory. The returned
// `scale` is reused by the hover marker's y-position so the dot always
// lands exactly on the drawn line, never independently recomputed.
function sparkPaths(pts, w, h, fixedMax) {
  if (pts.length < 2) return { line: '', area: '', scale: fixedMax || 1 }
  const scale = fixedMax || Math.max(...pts, 1)
  const line = pts
    .map((v, i) => {
      const x = (i / (pts.length - 1)) * w
      const y = fracToY(Math.min(Math.max(v, 0) / scale, 1), h)
      return `${i === 0 ? 'M' : 'L'}${x.toFixed(1)},${y.toFixed(1)}`
    })
    .join(' ')
  return { line, area: `${line} L${w},${h} L0,${h} Z`, scale }
}

// sparkPathsRange is sparkPaths' counterpart for a value that doesn't
// naturally start at 0 (temperature) -- an explicit [min,max] window
// instead of a 0-anchored scale, so a host running at a steady 55-65 °C
// doesn't look pinned to the top of an implied 0-100 chart.
function sparkPathsRange(pts, w, h, min, max) {
  if (pts.length < 2) return { line: '', area: '' }
  const span = Math.max(max - min, 1)
  const line = pts
    .map((v, i) => {
      const x = (i / (pts.length - 1)) * w
      const clamped = Math.min(Math.max(v, min), max)
      const y = fracToY((clamped - min) / span, h)
      return `${i === 0 ? 'M' : 'L'}${x.toFixed(1)},${y.toFixed(1)}`
    })
    .join(' ')
  return { line, area: `${line} L${w},${h} L0,${h} Z` }
}

const netPeak = computed(() => (netHistory.value.length ? Math.max(...netHistory.value) : 0))
const netAvg = computed(() =>
  netHistory.value.length ? netHistory.value.reduce((a, b) => a + b, 0) / netHistory.value.length : 0
)
const netSpark = computed(() => sparkPaths(netHistory.value, CHART_W, CHART_H))

// Row order: row 1 is CPU/Memory/Disk I/O, row 2 is Sessions/Network,
// then Temperature fills the grid's 6th cell (rendered separately below,
// after this list).
const charts = computed(() => {
  const cpu = host.value.cpu || {}
  const cpuSpark = sparkPaths(cpu.history || [], CHART_W, CHART_H, 100)
  const cpuChart = {
    id: 'cpu',
    label: t('monitoring.chart_cpu'),
    color: 'var(--cpu)',
    valueColor: 'var(--text)',
    valueNum: String(Math.round(cpu.now_percent || 0)),
    valueUnit: '%',
    peak: formatPercent(Math.round(cpu.peak_percent || 0)),
    avg: formatPercent(Math.round(cpu.avg_percent || 0)),
    history: cpu.history || [],
    formatValue: (v) => formatPercent(Math.round(v)),
    ...cpuSpark,
  }

  const mem = host.value.memory || {}
  const memSpark = sparkPaths(mem.history || [], CHART_W, CHART_H, 100)
  const memChart = {
    id: 'memory',
    label: t('monitoring.chart_memory'),
    color: 'var(--ram)',
    valueColor: 'var(--text)',
    valueNum: String(Math.round(mem.now_percent || 0)),
    valueUnit: '%',
    peak: formatPercent(Math.round(mem.peak_percent || 0)),
    avg: formatPercent(Math.round(mem.avg_percent || 0)),
    history: mem.history || [],
    formatValue: (v) => formatPercent(Math.round(v)),
    ...memSpark,
  }

  const dio = host.value.disk_io || {}
  const dioValue = splitRate(dio.now_bps || 0)
  const dioSpark = sparkPaths(dio.history || [], CHART_W, CHART_H)
  const dioChart = {
    id: 'diskio',
    label: t('monitoring.chart_diskio'),
    color: 'var(--stor)',
    valueColor: 'var(--text)',
    valueNum: dioValue.num,
    valueUnit: dioValue.unit,
    peak: formatRate(dio.peak_bps || 0),
    avg: formatRate(dio.avg_bps || 0),
    history: dio.history || [],
    formatValue: (v) => formatRate(v),
    ...dioSpark,
  }

  const sess = host.value.sessions || {}
  const sessUnit = t('monitoring.chart_sessions_unit')
  const sessSpark = sparkPaths(sess.history || [], CHART_W, CHART_H)
  const sessChart = {
    id: 'sessions',
    label: t('monitoring.chart_sessions'),
    color: 'var(--brand)',
    valueColor: 'var(--text)',
    valueNum: String(Math.round(sess.now || 0)),
    valueUnit: sessUnit,
    peak: Math.round(sess.peak || 0) + ' ' + sessUnit,
    avg: Math.round(sess.avg || 0) + ' ' + sessUnit,
    history: sess.history || [],
    formatValue: (v) => Math.round(v) + ' ' + sessUnit,
    ...sessSpark,
  }

  const netValue = splitRate(netNow.value)
  const network = {
    id: 'network',
    label: t('monitoring.chart_network'),
    color: 'var(--net)',
    valueColor: 'var(--text)',
    valueNum: netValue.num,
    valueUnit: netValue.unit,
    peak: formatRate(netPeak.value),
    avg: formatRate(netAvg.value),
    history: netHistory.value,
    formatValue: (v) => formatRate(v),
    ...netSpark.value,
  }

  return [cpuChart, memChart, dioChart, sessChart, network]
})

// Temperature is its own card shape (a mini-value grid + a multi-line
// spark chart), not the single-value template the 5 charts above share --
// same structural split the design itself makes. Three fixed, named
// categories (CPU, Chipset, Main disk -- the disk the OS is installed on)
// rather than "whatever hwmon sensors happen to be found first": CPU comes
// from a known CPU-temperature driver (coretemp/k10temp/...), Main disk
// from SMART's real reading for the disk backing "/", and Chipset only
// from a real Linux PCH driver -- most motherboards don't expose one at
// all, in which case it honestly shows "--" rather than guessing at a
// generic super-I/O sensor that might be measuring something else
// entirely (internal/hostmetrics.ReadChipsetTemperature's own doc comment
// has the detail).
//
// All available categories share ONE [min,max] window (padded, rounded to
// the nearest 5 °C) rather than each auto-scaling independently -- they're
// all the same unit on the same chart, so a steady 38 °C disk must not
// visually look as "active" as a swinging 46 °C CPU just because each
// picked its own local peak-to-floor range.
const TEMP_CATEGORIES = [
  { key: 'cpu', label: 'chart_temperature_cpu', color: 'var(--cpu)' },
  { key: 'chipset', label: 'chart_temperature_chipset', color: 'var(--ram)' },
  { key: 'main_disk', label: 'chart_temperature_main_disk', color: 'var(--stor)' },
]
const temps = computed(() => {
  const data = host.value.temperatures || {}
  const raw = TEMP_CATEGORIES.map((cat) => {
    const series = data[cat.key] || { available: false }
    return { ...cat, available: !!series.available, now: series.now, history: series.history || [] }
  })

  const allPoints = raw.filter((r) => r.available).flatMap((r) => r.history)
  let min = 0
  let max = 100
  if (allPoints.length) {
    min = Math.floor((Math.min(...allPoints) - 3) / 5) * 5
    max = Math.ceil((Math.max(...allPoints) + 3) / 5) * 5
    if (max - min < 10) max = min + 10
  }

  const mini = raw.map((r) => ({
    key: r.key,
    label: t(`monitoring.${r.label}`),
    color: r.color,
    available: r.available,
    value: r.available ? String(Math.round(r.now)) : '—',
    valueColor: r.available && r.now >= 70 ? 'var(--warn)' : 'var(--text)',
    line: r.available ? sparkPathsRange(r.history, CHART_W, CHART_H, min, max).line : '',
    historyRaw: r.history,
  }))
  return { anyAvailable: mini.some((m) => m.available), mini, min, max }
})

// A read-only mount being full is its normal state (nothing can be freed
// there), so it never gets a warning color or the low-space message.
function volumeColor(v) {
  if (v.read_only) return 'var(--text3)'
  const level = diskLevel(v.used_percent)
  return level ? `var(--${level})` : 'var(--stor)'
}

// Hover crosshair, shared across all 6 cards -- only one can be hovered at
// once, matching the design's own single `state.hover` field.
const hover = ref(null) // { id, r } -- r is the pointer's 0-1 fraction across the plot area

function onPlotMove(id, e) {
  const rect = e.currentTarget.getBoundingClientRect()
  const r = rect.width > 0 ? Math.max(0, Math.min(1, (e.clientX - rect.left) / rect.width)) : 0
  hover.value = { id, r }
}
function onPlotLeave() {
  hover.value = null
}

// tipSide flips the tooltip to the opposite side of the crosshair past the
// chart's midpoint, so it never runs off the card's edge.
function tipSide(xr) {
  return xr > 0.6
    ? { left: 'auto', right: `calc(${(100 - xr * 100).toFixed(2)}% + 10px)` }
    : { left: `calc(${(xr * 100).toFixed(2)}% + 10px)`, right: 'auto' }
}
function agoLabel(stepsFromEnd) {
  const secs = Math.round(stepsFromEnd * TICK_SECONDS)
  return secs ? `−${secs} ${t('common.unit_second')}` : t('monitoring.hover_now')
}

function chartHover(c) {
  const hv = hover.value
  if (!hv || hv.id !== c.id) return null
  const n = c.history.length
  if (n < 2) return null
  const i = Math.max(0, Math.min(n - 1, Math.round(hv.r * (n - 1))))
  const v = c.history[i]
  const xr = i / (n - 1)
  const side = tipSide(xr)
  return {
    x: `${(xr * 100).toFixed(2)}%`,
    y: `${((fracToY(Math.min(Math.max(v, 0) / c.scale, 1), CHART_H) / CHART_H) * 100).toFixed(2)}%`,
    value: c.formatValue(v),
    ago: agoLabel(n - 1 - i),
    tipLeft: side.left,
    tipRight: side.right,
  }
}

function tempHover() {
  const hv = hover.value
  if (!hv || hv.id !== 'temperature') return null
  const series = temps.value.mini.filter((m) => m.available && m.historyRaw.length > 1)
  if (!series.length) return null
  const n = series[0].historyRaw.length
  const i = Math.max(0, Math.min(n - 1, Math.round(hv.r * (n - 1))))
  const xr = i / (n - 1)
  const side = tipSide(xr)
  const { min, max } = temps.value
  const span = Math.max(max - min, 1)
  const rows = series.map((m) => {
    const v = m.historyRaw[Math.min(i, m.historyRaw.length - 1)]
    return {
      key: m.key,
      label: m.label,
      color: m.color,
      value: `${Math.round(v)} °C`,
      y: `${((fracToY((Math.min(Math.max(v, min), max) - min) / span, CHART_H) / CHART_H) * 100).toFixed(2)}%`,
    }
  })
  return { x: `${(xr * 100).toFixed(2)}%`, ago: agoLabel(n - 1 - i), tipLeft: side.left, tipRight: side.right, rows }
}

// The dashboard's disk warning leads here. The cards above grow while they
// load, so stay on the volumes until that is over or the user scrolls.
let follow = null
function stopFollowing() {
  if (!follow) return
  follow.disconnect()
  follow = null
  for (const e of ['wheel', 'touchstart', 'keydown', 'pointerdown']) window.removeEventListener(e, stopFollowing)
}
function followVolumes() {
  follow = new ResizeObserver(() => { if (volumesCard.value) volumesCard.value.scrollIntoView({ block: 'end' }) })
  follow.observe(volumesCard.value.parentElement)
  for (const e of ['wheel', 'touchstart', 'keydown', 'pointerdown']) window.addEventListener(e, stopFollowing, { passive: true })
  setTimeout(stopFollowing, 4000)
}

onMounted(() => {
  if (route.hash === '#volumes') followVolumes()
  loadAll()
  loadVolumes()
  pollTimer = setInterval(loadAll, 2000)
})
onUnmounted(() => {
  stopFollowing()
  if (pollTimer) clearInterval(pollTimer)
})
</script>

<template>
  <div class="mon-page">
    <div class="mon-topbar">
      <div class="mon-range-group">
        <button
          v-for="r in RANGES"
          :key="r.id"
          type="button"
          class="mon-range-btn"
          :class="{ 'mon-range-btn-active': selectedRange === r.id }"
          :aria-pressed="selectedRange === r.id"
          @click="pickRange(r.id)"
        >{{ t(`monitoring.range_${r.id}`) }}</button>
      </div>
      <div class="mon-live-indicator">
        <span class="mon-live-dot" :class="{ 'mon-live-dot-err': netError }"></span>
        {{ netError ? t('monitoring.live_indicator_error') : t('monitoring.live_indicator') }}
      </div>
    </div>

    <div class="mon-chart-grid">
      <div v-for="c in charts" :key="c.id" class="card mon-chart-card">
        <div class="mon-chart-head">
          <div class="mon-chart-head-main">
            <div class="mon-chart-label">{{ c.label }}</div>
            <div class="mon-chart-value-row">
              <span class="mon-chart-value" :style="{ color: c.valueColor }">{{ c.valueNum }}</span>
              <span v-if="c.valueUnit" class="mon-chart-unit">{{ c.valueUnit }}</span>
            </div>
          </div>
          <div class="mon-chart-stats">
            <div class="mon-chart-stat-label">{{ t('monitoring.peak_label') }}</div>
            <div class="mon-chart-stat-value">{{ c.peak }}</div>
            <div class="mon-chart-stat-label" style="margin-top:4px">{{ t('monitoring.avg_label') }}</div>
            <div class="mon-chart-stat-value">{{ c.avg }}</div>
          </div>
        </div>
        <div class="mon-chart-plot" @mousemove="onPlotMove(c.id, $event)" @mouseleave="onPlotLeave">
          <svg viewBox="0 0 300 88" preserveAspectRatio="none" class="mon-chart-svg">
            <path :d="c.area" :fill="c.color" opacity=".18" />
            <path :d="c.line" fill="none" :stroke="c.color" stroke-width="1.8" stroke-linejoin="round" stroke-linecap="round" />
          </svg>
          <template v-if="chartHover(c)">
            <div class="mon-chart-hover-line" :style="{ left: chartHover(c).x }"></div>
            <div class="mon-chart-hover-dot" :style="{ left: chartHover(c).x, top: chartHover(c).y, borderColor: c.color }"></div>
            <div class="mon-chart-hover-tip" :style="{ left: chartHover(c).tipLeft, right: chartHover(c).tipRight }">
              <span class="mon-chart-hover-value">{{ chartHover(c).value }}</span>
              <span class="mon-chart-hover-ago">{{ chartHover(c).ago }}</span>
            </div>
          </template>
        </div>
      </div>

      <div class="card mon-chart-card">
        <div class="mon-chart-head" style="display:block">
          <div class="mon-chart-label">{{ t('monitoring.chart_temperature') }}</div>
          <div class="mon-temp-mini-grid">
            <div v-for="s in temps.mini" :key="s.key" class="mon-temp-mini">
              <div class="mon-temp-mini-value-row">
                <span class="mon-temp-mini-value" :style="{ color: s.valueColor }">{{ s.value }}</span>
                <span v-if="s.available" class="mon-temp-mini-unit">°C</span>
              </div>
              <div class="mon-temp-mini-label-row">
                <span class="mon-temp-mini-dot" :style="{ background: s.color }"></span>
                <span class="mon-temp-mini-label">{{ s.label }}</span>
              </div>
            </div>
          </div>
        </div>
        <div class="mon-chart-plot" @mousemove="onPlotMove('temperature', $event)" @mouseleave="onPlotLeave">
          <svg viewBox="0 0 300 88" preserveAspectRatio="none" class="mon-chart-svg">
            <path v-for="s in temps.mini" :key="s.key" :d="s.line" fill="none" :stroke="s.color" stroke-width="1.8" stroke-linejoin="round" stroke-linecap="round" />
          </svg>
          <template v-if="tempHover()">
            <div class="mon-chart-hover-line" :style="{ left: tempHover().x }"></div>
            <div v-for="r in tempHover().rows" :key="r.key" class="mon-chart-hover-dot" :style="{ left: tempHover().x, top: r.y, borderColor: r.color }"></div>
            <div class="mon-temp-hover-tip" :style="{ left: tempHover().tipLeft, right: tempHover().tipRight }">
              <div class="mon-temp-hover-ago">{{ tempHover().ago }}</div>
              <div v-for="r in tempHover().rows" :key="r.key" class="mon-temp-hover-row">
                <span class="mon-temp-hover-swatch" :style="{ background: r.color }"></span>
                <span class="mon-temp-hover-label">{{ r.label }}</span>
                <span class="mon-temp-hover-value">{{ r.value }}</span>
              </div>
            </div>
          </template>
        </div>
        <div v-if="!temps.anyAvailable" class="mon-chart-note">{{ t('monitoring.temp_no_sensors') }}</div>
      </div>
    </div>

    <SmartDiskCard />

    <div ref="volumesCard" class="card">
      <div class="card-row-head">
        <div class="card-title">{{ t('monitoring.volumes_title') }}</div>
      </div>
      <div v-if="volumes.length" class="mon-vol-list">
        <div v-for="v in volumes" :key="v.mount_point" class="mon-vol-row">
          <div class="mon-vol-head">
            <span class="mon-vol-mount">{{ v.mount_point }}</span>
            <span class="mon-vol-sub">{{ v.device }} · {{ v.fs_type }}</span>
            <span v-if="v.read_only" class="mon-vol-ro">{{ t('monitoring.volumes_read_only') }}</span>
            <div style="flex:1"></div>
            <span class="mon-vol-text" :style="{ color: diskLevel(v.used_percent) && !v.read_only ? volumeColor(v).replace(')', '-text)') : 'var(--text2)' }">{{ formatSize(v.used_bytes) }} / {{ formatSize(v.total_bytes) }}</span>
          </div>
          <div class="mon-vol-bar">
            <div class="mon-vol-bar-fill" :style="{ width: v.used_percent + '%', background: volumeColor(v) }"></div>
          </div>
          <div v-if="diskLevel(v.used_percent) && !v.read_only" class="mon-vol-warn">{{ t('monitoring.volumes_warn') }}</div>
        </div>
      </div>
      <div v-else class="mon-placeholder-body">
        <p>{{ t('monitoring.volumes_placeholder') }}</p>
      </div>
    </div>
  </div>
</template>
