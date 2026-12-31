<script setup>
import { ref, computed, nextTick, onMounted, onBeforeUnmount, watch } from 'vue'
import CodeMirror from 'codemirror'
import 'codemirror/lib/codemirror.css'
import 'codemirror/theme/material-darker.css'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useToast } from '../toast'
import { useConfirm } from '../confirm'
import { useTheme } from '../theme'
import { formatSize } from '../format'
import { useUnsaved } from '../unsaved'

const props = defineProps({
  path: { type: String, required: true },
  name: { type: String, required: true },
  content: { type: String, required: true },
  size: { type: Number, required: true },
  mode: { type: String, default: '' },
  writable: { type: Boolean, default: true },
  encoding: { type: String, default: 'utf-8' },
  hash: { type: String, default: '' },
})
const emit = defineEmits(['close', 'saved'])

const { t } = useI18n()
const { show: toast } = useToast()
const { show: confirmShow } = useConfirm()
const { mode: themeMode } = useTheme()


const content = ref(props.content)
const originalContent = ref(props.content)
const saving = ref(false)
const hash = ref(props.hash)
const dirty = computed(() => content.value !== originalContent.value)
useUnsaved(() => dirty.value, () => emit('close'))
const metaLine = computed(() => `${props.path} · ${formatSize(props.size)}${props.mode ? ' · ' + props.mode : ''}${props.encoding === 'utf-8' ? '' : ' · ' + props.encoding}`)
const statusLine = computed(() => props.writable
  ? t('files.editor_status_lines', { count: content.value.split('\n').length })
  : t('files.editor_status_readonly'))

// ---- CodeMirror: same imperative-outside-reactivity pattern as
// SmbConfView -- content stays the single source of truth, CM's own
// 'change' event is the only thing that ever writes into it.
const editorHost = ref(null)
let cm = null

function computeIsDark() {
  if (themeMode.value === 'dark') return true
  if (themeMode.value === 'light') return false
  return window.matchMedia('(prefers-color-scheme: dark)').matches
}
const isDark = ref(computeIsDark())
function onSchemeChange() { isDark.value = computeIsDark() }
let mq
watch(themeMode, () => { isDark.value = computeIsDark() })
watch(isDark, (v) => { if (cm) cm.setOption('theme', v ? 'material-darker' : 'default') })

function mountEditor() {
  if (!editorHost.value || cm) return
  cm = CodeMirror(editorHost.value, {
    value: content.value,
    lineNumbers: true,
    theme: isDark.value ? 'material-darker' : 'default',
    indentUnit: 2,
    styleActiveLine: true,
    lineWrapping: false,
    readOnly: !props.writable,
  })
  cm.setSize('100%', '100%')
  cm.on('change', () => {
    const v = cm.getValue()
    if (v !== content.value) content.value = v
  })
  // CodeMirror turns every line ending into \n; compare like with like.
  content.value = originalContent.value = cm.getValue()
  cm.focus()
}

function requestClose() {
  if (!dirty.value) { emit('close'); return }
  confirmShow({
    title: t('files.editor_discard_title'),
    body: t('files.editor_discard_body'),
    actionLabel: t('files.editor_discard_action'),
    color: 'var(--err)', soft: 'var(--err-soft)', icon: 'x',
    onConfirm: () => emit('close'),
  })
}

// force: overwrite even though someone else changed the file meanwhile.
async function save(force) {
  if (!props.writable || saving.value || !dirty.value) return
  const sent = content.value
  saving.value = true
  try {
    const res = await api.post('/api/v1/files/write', { path: props.path, content: sent, hash: force === true ? '' : hash.value })
    hash.value = res.hash
    originalContent.value = sent
    toast(t('files.editor_saved_toast'), props.name, 'ok')
    emit('saved')
  } catch (err) {
    if (err.code === 'file_changed') {
      confirmShow({
        title: t('files.editor_changed_title'),
        body: err.message,
        actionLabel: t('files.overwrite_confirm_action'),
        color: 'var(--warn)', soft: 'var(--warn-soft)', icon: 'file',
        onConfirm: () => save(true),
      })
      return
    }
    toast(t('common.error_title'), err.message, 'err')
  } finally {
    saving.value = false
  }
}

function onKeydown(evt) {
  if ((evt.ctrlKey || evt.metaKey) && evt.key === 's') {
    evt.preventDefault()
    save()
  }
}

onMounted(async () => {
  mq = window.matchMedia('(prefers-color-scheme: dark)')
  mq.addEventListener('change', onSchemeChange)
  document.addEventListener('keydown', onKeydown)
  await nextTick()
  mountEditor()
})
onBeforeUnmount(() => {
  if (mq) mq.removeEventListener('change', onSchemeChange)
  document.removeEventListener('keydown', onKeydown)
  cm = null
})
</script>

<template>
  <div class="modal-overlay" v-modal="requestClose">
    <div class="editor-modal">
      <div class="editor-modal-header">
        <Icon name="file" :size="18" stroke="var(--text3)" />
        <div style="min-width:0;flex:1">
          <div class="editor-modal-name">{{ name }}</div>
          <div class="editor-modal-meta">{{ metaLine }}</div>
        </div>
        <span v-if="!writable" class="editor-modal-badge">{{ t('files.editor_readonly_badge') }}</span>
        <button type="button" class="editor-modal-close" :title="t('common.close')" :aria-label="t('common.close')" @click="requestClose">
          <Icon name="x" :size="14" />
        </button>
      </div>
      <div class="editor-modal-body">
        <div ref="editorHost" class="editor-modal-host"></div>
      </div>
      <div class="editor-modal-footer">
        <div class="editor-modal-status">{{ statusLine }}</div>
        <button type="button" class="btn btn-secondary" @click="requestClose">{{ t('files.editor_close') }}</button>
        <button type="button" class="btn btn-primary" :disabled="!writable || !dirty || saving" @click="save()">{{ saving ? t('files.editor_saving') : t('files.editor_save') }}</button>
      </div>
    </div>
  </div>
</template>
