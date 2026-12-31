// Application-wide defaults (GET/PUT /api/v1/settings), backed by the
// server's `settings` key/value table -- distinct from a per-browser
// preference (prefs.js), which always wins over
// whatever is set here once a viewer has made their own choice. A
// module-level singleton: this is app-wide state, loaded once at boot
// in App.vue before the locale is applied.
import { ref } from 'vue'
import { api } from './api'
import { applySite } from './theme'

const DEFAULTS = { default_locale: 'en', date_format: 'ymd_24h', default_view: 'list', show_hidden: 'false', default_theme: 'light', default_accent: '#00BBAB' }

const defaultLocale = ref(DEFAULTS.default_locale)
const dateFormat = ref(DEFAULTS.date_format)
const defaultView = ref(DEFAULTS.default_view)
const defaultShowHidden = ref(DEFAULTS.show_hidden)
const defaultTheme = ref(DEFAULTS.default_theme)
const defaultAccent = ref(DEFAULTS.default_accent)
const loaded = ref(false)

// The full settings response, kept around for keys that don't get their
// own named ref above -- Settings > Service/Security/Files/Logging's own
// admin-only values (session timeout, share defaults, ...) aren't
// consumed anywhere else in the app the way locale/view are, so
// there's no need to grow this file by one ref per key. confirm.js also
// reads `raw` directly for confirm_dangerous_actions.
const raw = ref({})

async function load() {
  try {
    const s = await api.get('/api/v1/settings')
    raw.value = s
    defaultLocale.value = s.default_locale || DEFAULTS.default_locale
    dateFormat.value = s.date_format || DEFAULTS.date_format
    defaultView.value = s.default_view || DEFAULTS.default_view
    defaultShowHidden.value = s.show_hidden || DEFAULTS.show_hidden
    defaultTheme.value = s.default_theme || DEFAULTS.default_theme
    defaultAccent.value = s.default_accent || DEFAULTS.default_accent
    applySite(defaultTheme.value, defaultAccent.value)
  } catch (e) {
    // A fresh install (or a transient failure) still boots the app with
    // the hardcoded defaults above rather than blocking on this call.
  }
  loaded.value = true
}

// One after the other, or two quick changes could be stored the wrong way round.
let queue = Promise.resolve()
function update(key, value) {
  const done = queue.then(() => store(key, value))
  queue = done.catch(() => {})
  return done
}
async function store(key, value) {
  await api.put('/api/v1/settings', { [key]: value })
  raw.value = { ...raw.value, [key]: value }
  if (key === 'default_locale') defaultLocale.value = value
  if (key === 'date_format') dateFormat.value = value
  if (key === 'default_view') defaultView.value = value
  if (key === 'show_hidden') defaultShowHidden.value = value
  if (key === 'default_theme') defaultTheme.value = value
  if (key === 'default_accent') defaultAccent.value = value
  if (key === 'default_theme' || key === 'default_accent') applySite(defaultTheme.value, defaultAccent.value)
}

// How full a disk is, against Settings > Files & shares' capacity threshold:
// 'err', 'warn' or ''. Every screen that colours or warns about disk usage
// asks here.
function diskLevel(pct) {
  const threshold = Number(raw.value.disk_alert_threshold) || 80
  if (typeof pct !== 'number' || pct < threshold) return ''
  return pct >= Math.max(threshold, 90) ? 'err' : 'warn'
}

function pad(n) { return String(n).padStart(2, '0') }

// The three formats offered in Settings > General. Each `label` is a
// worked example against the same fixed date so the option list itself
// doubles as a preview -- nobody has to guess what "dmy_24h" looks like.
const FORMATS = {
  ymd_24h: { fn: (d) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}` },
  dmy_24h: { fn: (d) => `${pad(d.getDate())}/${pad(d.getMonth() + 1)}/${d.getFullYear()} ${pad(d.getHours())}:${pad(d.getMinutes())}` },
  mdy_12h: { fn: (d) => {
    let h = d.getHours()
    const ampm = h >= 12 ? 'PM' : 'AM'
    h = h % 12 || 12
    return `${pad(d.getMonth() + 1)}/${pad(d.getDate())}/${d.getFullYear()} ${pad(h)}:${pad(d.getMinutes())} ${ampm}`
  } },
}

function formatDate(ts) {
  const d = ts instanceof Date ? ts : new Date(ts)
  if (isNaN(d)) return String(ts)
  const fmt = FORMATS[dateFormat.value] || FORMATS.ymd_24h
  return fmt.fn(d)
}

export function useSettings() {
  return { defaultLocale, dateFormat, defaultView, defaultShowHidden, defaultTheme, defaultAccent, raw, loaded, load, update, formatDate, FORMATS, diskLevel }
}
