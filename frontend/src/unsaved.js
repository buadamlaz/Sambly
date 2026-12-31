// Screens with an editor register here, so that neither a click elsewhere,
// the browser's Back button, a closed tab nor an expired session throws
// unsaved text away without asking.
import { onBeforeUnmount, onMounted } from 'vue'
import { useConfirm } from './confirm'
import { useI18n } from './i18n'

const editors = new Set() // { isDirty(), discard?() }

export function anyUnsaved() {
  return Array.from(editors).some((e) => e.isDirty())
}

export function useUnsaved(isDirty, discard) {
  const entry = { isDirty, discard }
  onMounted(() => editors.add(entry))
  onBeforeUnmount(() => editors.delete(entry))
}

// Resolves to whether it is all right to go on.
let asking = false
export function confirmDiscard() {
  if (!anyUnsaved()) return Promise.resolve(true)
  if (asking) return Promise.resolve(false) // Back pressed twice: one question is enough
  asking = true
  return ask().finally(() => { asking = false })
}

function ask() {
  const { t } = useI18n()
  return new Promise((resolve) => {
    useConfirm().show({
      title: t('files.editor_discard_title'),
      body: t('files.editor_discard_body'),
      actionLabel: t('files.editor_discard_action'),
      color: 'var(--err)', soft: 'var(--err-soft)', icon: 'x',
      onConfirm: () => {
        for (const e of Array.from(editors)) {
          editors.delete(e)
          if (e.discard) e.discard()
        }
        resolve(true)
      },
      onCancel: () => resolve(false),
    })
  })
}

window.addEventListener('beforeunload', (e) => {
  if (anyUnsaved()) e.preventDefault()
})
