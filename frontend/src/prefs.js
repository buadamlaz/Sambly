// What somebody picked in this browser: language, theme, accent colour,
// sidebar and the file list's look. Kept in cookies for a year, renewed on
// every visit. A pick wins over the site's default (Settings > General);
// without one the site's default applies. Cookies rather than localStorage,
// so that the server can already send the page in the right theme.
const OLD_KEYS = {
  lang: 'sambly.locale',
  theme: 'sambly.theme',
  accent: 'sambly.theme.accent',
  sidebar: 'sambly.sidebarCollapsed',
  files_view: 'sambly.files.view',
  files_hidden: 'sambly.files.showhidden',
}
const memory = {} // for a browser that refuses cookies

function write(name, value, seconds) {
  const secure = location.protocol === 'https:' ? '; secure' : ''
  document.cookie = `sambly_${name}=${encodeURIComponent(value)}; path=/; max-age=${seconds}; samesite=lax${secure}`
}

// The pick, or null.
export function pref(name) {
  return name in memory ? memory[name] : null
}
export function setPref(name, value) {
  memory[name] = value
  write(name, value, 31536000)
}
export function clearPrefs() {
  for (const name in OLD_KEYS) {
    delete memory[name]
    write(name, '', 0)
  }
}

const stored = Object.fromEntries(document.cookie.split('; ').map((c) => {
  const i = c.indexOf('=')
  return [c.slice(0, i), c.slice(i + 1)]
}))
for (const name in OLD_KEYS) {
  let value = null
  try {
    if (stored['sambly_' + name]) value = decodeURIComponent(stored['sambly_' + name])
    else value = localStorage.getItem(OLD_KEYS[name]) // where it was before
    localStorage.removeItem(OLD_KEYS[name])
  } catch (e) { /* damaged, or no storage: as if nothing was picked */ }
  if (value) setPref(name, value)
}
