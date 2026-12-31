// Shared confirmation modal state: icon, title as a question, consequence sentence, an optional
// monospace command/detail line, an optional amber impact block. Used by
// any screen needing a destructive-or-consequential confirmation.
import { reactive } from 'vue'
import { useSettings } from './settings'

const state = reactive({
  visible: false,
  title: '',
  body: '',
  detail: '',
  impact: '',
  actionLabel: '',
  color: 'var(--brand)',
  soft: 'var(--brand-soft)',
  icon: 'check',
  onConfirm: null,
  onCancel: null,
})

const waiting = []

// opts: title, body, detail?, impact?, actionLabel, color, soft, icon,
// onConfirm, onCancel?, dangerous?
//
// dangerous marks a call site as one of the specific actions Settings >
// Security's "Require confirmation for destructive actions" toggle
// governs (deletions, disconnects, service stops -- never a plain
// unsaved-changes guard like ShareWizard's or TextEditorModal's own
// discard prompt, which always fires regardless of this setting). When
// an admin has turned that toggle off, a dangerous confirm skips the
// modal and runs onConfirm immediately.
function show(opts) {
  if (opts.dangerous) {
    const { raw } = useSettings()
    if (raw.value.confirm_dangerous_actions === 'false') {
      if (opts.onConfirm) opts.onConfirm()
      return
    }
  }
  // Another question is open: this one waits its turn.
  if (state.visible) {
    waiting.push(opts)
    return
  }
  Object.assign(state, {
    visible: true,
    title: opts.title || '',
    body: opts.body || '',
    detail: opts.detail || '',
    impact: opts.impact || '',
    actionLabel: opts.actionLabel || '',
    color: opts.color || 'var(--brand)',
    soft: opts.soft || 'var(--brand-soft)',
    icon: opts.icon || 'check',
    onConfirm: opts.onConfirm || null,
    onCancel: opts.onCancel || null,
  })
}

function hide() {
  state.visible = false
  state.onConfirm = null
  state.onCancel = null
  // After the answer has been dealt with, which may itself ask again.
  setTimeout(() => { if (!state.visible && waiting.length) show(waiting.shift()) }, 0)
}

// Dismissal (Cancel button, backdrop click) -- distinct from hide() so
// confirmAction can clear state without also firing onCancel.
function cancel() {
  const cb = state.onCancel
  hide()
  if (cb) cb()
}

async function confirmAction() {
  const cb = state.onConfirm
  hide()
  if (cb) await cb()
}

// For a change of screen: nothing that belonged to the old one is asked.
function drop() {
  waiting.length = 0
  if (state.visible) cancel()
}

export function useConfirm() {
  return { state, show, hide, cancel, drop, confirmAction }
}
