// Shared right-click/"..." action menu state (rendered once at the app level so any screen can open one).
// Items: [{ label, key?, danger?, run }] or [{ sep: true }] as a divider.
import { reactive } from 'vue'

const state = reactive({
  visible: false,
  x: 0,
  y: 0,
  title: '',
  items: [],
})

// opts: x, y, title?, items
function show(opts) {
  Object.assign(state, {
    visible: true,
    x: opts.x,
    y: opts.y,
    title: opts.title || '',
    items: opts.items || [],
  })
}

function hide() {
  state.visible = false
}

export function useContextMenu() {
  return { state, show, hide }
}
