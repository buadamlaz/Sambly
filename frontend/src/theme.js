// Light/dark/system theme and accent colour. What was picked in this browser
// (prefs.js) wins over the site's default (Settings > General).
import { ref } from 'vue'
import { pref, setPref } from './prefs'

const MODES = ['light', 'dark', 'system']
// The logo's teal, defined in tokens.css: its hand-tuned values apply as they are.
export const DEFAULT_ACCENT = '#00BBAB'
export const ACCENTS = [
  { id: 'teal', color: DEFAULT_ACCENT },
  { id: 'indigo', color: '#4F63FF' },
  { id: 'violet', color: '#7C3AED' },
  { id: 'amber', color: '#D97706' },
  { id: 'slate', color: '#475569' },
]
const validAccent = (hex) => ACCENTS.some((a) => a.color === hex)

// The server writes the site's defaults into the page, so that the login
// screen never starts in the wrong colours.
const site = {
  theme: document.documentElement.dataset.siteTheme || 'light',
  accent: document.documentElement.dataset.siteAccent || DEFAULT_ACCENT,
}
const ownMode = () => (MODES.includes(pref('theme')) ? pref('theme') : null)
const ownAccent = () => (validAccent(pref('accent')) ? pref('accent') : null)
const mode = ref(ownMode() || site.theme)
const accent = ref(ownAccent() || site.accent)

function resolvedDark() {
  if (mode.value === 'dark') return true
  if (mode.value === 'light') return false
  try { return window.matchMedia('(prefers-color-scheme: dark)').matches } catch (e) { return false }
}

// Mixes two colours; --brand and --brand-soft are derived from a single accent
// colour with it.
function mix(a, b, w) {
  const h = (x) => [1, 3, 5].map((i) => parseInt(x.slice(i, i + 2), 16))
  const [r1, g1, b1] = h(a)
  const [r2, g2, b2] = h(b)
  const c = (x, y) => Math.round(x * (1 - w) + y * w).toString(16).padStart(2, '0')
  return '#' + c(r1, r2) + c(g1, g2) + c(b1, b2)
}

function luminance(hex) {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const v = parseInt(hex.slice(i, i + 2), 16) / 255
    return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
function contrast(a, b) {
  const [x, y] = [luminance(a), luminance(b)].sort((p, q) => q - p)
  return (x + 0.05) / (y + 0.05)
}
// color, moved towards the given end only as far as it takes to be readable
// (4.5:1) on every one of the backgrounds.
function readable(color, towards, ...backgrounds) {
  let out = color
  for (let w = 0; w <= 1 && backgrounds.some((b) => contrast(out, b) < 4.5); w += 0.04) out = mix(color, towards, w)
  return out
}

function applyAccent() {
  const root = document.documentElement
  if (accent.value === DEFAULT_ACCENT) {
    for (const v of ['--brand', '--brand-soft', '--brand-text', '--brand-fill']) root.style.removeProperty(v)
    return
  }
  const dark = resolvedDark()
  const brand = dark ? mix(accent.value, '#FFFFFF', 0.34) : accent.value
  root.style.setProperty('--brand', brand)
  const soft = dark ? mix(accent.value, '#0F1117', 0.78) : mix(accent.value, '#FFFFFF', 0.90)
  root.style.setProperty('--brand-soft', soft)
  root.style.setProperty('--brand-text', dark ? readable(brand, '#FFFFFF', '#1B2029', soft) : readable(brand, '#000000', '#F8FAFD', soft))
  root.style.setProperty('--brand-fill', readable(accent.value, '#000000', '#FFFFFF')) // under white button text
}

function apply(m) {
  const root = document.documentElement
  if (m === 'dark' || m === 'light') root.setAttribute('data-theme', m)
  else root.removeAttribute('data-theme')
  applyAccent()
}
apply(mode.value)

try {
  window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => {
    if (mode.value === 'system') applyAccent()
  })
} catch (e) { /* matchMedia listener unsupported -- system mode still works, just without a live flip */ }

function setMode(m) {
  setPref('theme', m)
  mode.value = m
  apply(m)
}

function setAccent(hex) {
  setPref('accent', hex)
  accent.value = hex
  applyAccent()
}

// The site's defaults, as loaded or just changed in Settings. Also after
// clearPrefs, without arguments.
export function applySite(theme = site.theme, siteAccent = site.accent) {
  site.theme = MODES.includes(theme) ? theme : 'light'
  site.accent = validAccent(siteAccent) ? siteAccent : DEFAULT_ACCENT
  mode.value = ownMode() || site.theme
  accent.value = ownAccent() || site.accent
  apply(mode.value)
}

export function useTheme() {
  return { mode, setMode, accent, setAccent, ownMode, ownAccent }
}
