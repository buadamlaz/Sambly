// v-modal="close" on a dialog's overlay gives it what every dialog needs:
// Escape closes it (only the topmost one), Tab stays inside it, focus moves
// in when it opens and back when it closes, and screen readers are told
// what it is. A click on the overlay closes it too, but not the end of a drag
// that began inside. close may be null for a dialog that can't be dismissed.
//
// Focus goes to the first [data-autofocus] element, else the first field,
// else the dialog itself.
const stack = []
let titles = 0

const FOCUSABLE = 'a[href],button:not([disabled]),input:not([disabled]):not([type=hidden]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])'

function focusables(el) {
  return Array.from(el.querySelectorAll(FOCUSABLE)).filter((x) => x.offsetParent !== null)
}

export function anyModalOpen() {
  return stack.length > 0
}

// Capture phase: runs before any screen's own shortcuts.
window.addEventListener('keydown', (e) => {
  const top = stack[stack.length - 1]
  if (!top || e.isComposing) return
  if (e.key === 'Escape') {
    e.preventDefault()
    e.stopPropagation()
    if (top.close) top.close()
    return
  }
  if (e.key !== 'Tab' || (e.target.closest && e.target.closest('.CodeMirror'))) return
  const list = focusables(top.el)
  if (!list.length) { e.preventDefault(); return }
  const first = list[0]
  const last = list[list.length - 1]
  if (!top.el.contains(document.activeElement)) { e.preventDefault(); first.focus() }
  else if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus() }
  else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus() }
}, true)

export const vModal = {
  mounted(el, { value }) {
    const entry = { el, close: value, before: document.activeElement }
    el._modal = entry
    stack.push(entry)
    el.setAttribute('role', 'dialog')
    el.setAttribute('aria-modal', 'true')
    const title = el.querySelector('.modal-title,.modal-form-title,.wizard-title,.drawer-title,.editor-modal-name,.fb-shortcuts-modal-title,h1')
    if (title) {
      if (!title.id) title.id = 'dialog-title-' + ++titles
      el.setAttribute('aria-labelledby', title.id)
    }
    el.addEventListener('pointerdown', (e) => { entry.pressed = e.target === el })
    el.addEventListener('click', (e) => { if (e.target === el && entry.pressed && entry.close) entry.close() })
    el.tabIndex = -1
    const target = el.querySelector('[data-autofocus]') || el.querySelector('input:not([disabled]):not([type=checkbox]):not([type=file]),select,textarea') || el
    target.focus({ preventScroll: true })
  },
  updated(el, { value }) {
    if (el._modal) el._modal.close = value
  },
  beforeUnmount(el) {
    const i = stack.indexOf(el._modal)
    if (i >= 0) stack.splice(i, 1)
    const { before } = el._modal
    if (before && before.isConnected && before.focus) before.focus({ preventScroll: true })
  },
}
