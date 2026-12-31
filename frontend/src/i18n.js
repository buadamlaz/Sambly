// Loads the active locale's translation bundle from the backend
// (GET /api/v1/i18n/{locale}) -- docs/I18N.md.
// A module-level singleton (not a per-component composable) since
// locale is genuinely app-wide state; ref()/reactive() work fine outside
// component setup().
import { ref } from 'vue'
import { pref, setPref } from './prefs'

// One entry per directory in locales/. A language's own name is shown in that
// language, never translated.
export const LANGS = [
  ['en', 'English'], ['tr', 'Türkçe'], ['de', 'Deutsch'], ['es', 'Español'], ['fr', 'Français'], ['it', 'Italiano'],
  ['nl', 'Nederlands'], ['pl', 'Polski'], ['pt-BR', 'Português (Brasil)'], ['cs', 'Čeština'], ['uk', 'Українська'],
  ['ru', 'Русский'], ['zh-CN', '简体中文'], ['ja', '日本語'], ['ko', '한국어'], ['hi', 'हिन्दी'], ['id', 'Bahasa Indonesia'],
].map(([id, label]) => ({ id, label, code: id.slice(0, 2).toUpperCase() }))
const ownLocale = () => (LANGS.some((l) => l.id === pref('lang')) ? pref('lang') : null)

const strings = ref({})
const locale = ref('en')
let plurals = new Intl.PluralRules('en')

function t(key, vars) {
  // "_one", "_few" and so on for the count, as the language needs them.
  const form = vars && 'count' in vars && plurals.select(Number(vars.count))
  let value = (form && strings.value[key + '_' + form]) || strings.value[key] || key
  if (vars) {
    for (const name in vars) value = value.replaceAll('{' + name + '}', vars[name])
  }
  return value
}

let request = 0 // of two quick choices the last one counts
async function load(requested) {
  const mine = ++request
  const res = await fetch('/api/v1/i18n/' + encodeURIComponent(requested))
  const data = await res.json()
  if (mine !== request) return locale.value
  plurals = new Intl.PluralRules(data.locale)
  locale.value = data.locale
  strings.value = data.strings
  document.documentElement.lang = data.locale
  return data.locale
}

// Error messages come from the server, which goes by the same cookie and the
// same site default.
function setLocale(requested) {
  setPref('lang', requested)
  return load(requested)
}

// A language picked in this browser wins over the site's default
// (settings.js: default_locale).
function preferredLocale(serverDefault) {
  return ownLocale() || serverDefault || 'en'
}

// Whether this browser has picked a language of its own.
function hasOwnLocale() {
  return !!ownLocale()
}

export function useI18n() {
  return { t, load, setLocale, preferredLocale, hasOwnLocale, locale }
}
