// Sidebar collapsed/expanded state, kept per browser (prefs.js) -- shared
// between AppShell's own collapse toggle and the Profile screen's "Start
// with the sidebar collapsed", so either one changes the same live state.
import { ref } from 'vue'
import { pref, setPref } from './prefs'

const collapsed = ref(pref('sidebar') === '1')

function setCollapsed(v) {
  collapsed.value = v
  setPref('sidebar', v ? '1' : '0')
}

// After clearPrefs.
function resetCollapsed() {
  collapsed.value = false
}

function toggleCollapsed() {
  setCollapsed(!collapsed.value)
}

export function useLayout() {
  return { collapsed, setCollapsed, resetCollapsed, toggleCollapsed }
}
