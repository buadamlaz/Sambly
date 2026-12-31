<script setup>
import { ref, computed, nextTick, onMounted, onBeforeUnmount, watch } from 'vue'
import CodeMirror from 'codemirror'
import 'codemirror/lib/codemirror.css'
import 'codemirror/mode/properties/properties.js'
import 'codemirror/theme/material-darker.css'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useToast } from '../toast'
import { useConfirm } from '../confirm'
import { useSettings } from '../settings'
import { useTheme } from '../theme'
import { useUnsaved } from '../unsaved'
import { sambaStatus, refreshSambaStatus } from '../samba'

const { t } = useI18n()
const { show: toast } = useToast()
const { show: confirmShow } = useConfirm()
const { formatDate, raw: settings } = useSettings()
const { mode: themeMode } = useTheme()

// Samba also accepts a comment after the closing bracket.
const SECTION_RE = /^\s*(\[[^\]]+\])\s*([;#].*)?$/
const LINE_RE = /line\s+(\d+)/i

const content = ref('')
const originalContent = ref('')
const meta = ref({ path: '', modifiedAt: null, modifiedBy: '' })
const confNote = (res) => {
  if (res.other_path) return t('smbconf.other_note', { path: res.other_path })
  return res.exists ? '' : t('smbconf.absent_note')
}
const backups = ref([])
const validation = ref(null)
const validating = ref(false)
const applying = ref(false)

const dirty = computed(() => content.value !== originalContent.value)
useUnsaved(() => dirty.value)
let hash = '' // of the version being edited, so a newer one isn't overwritten
const contentLines = computed(() => content.value.split('\n'))
const sections = computed(() =>
  contentLines.value
    .map((l, i) => ({ raw: SECTION_RE.exec(l)?.[1], line: i + 1 }))
    .filter((x) => x.raw)
)
const editorStats = computed(() => t('smbconf.editor_stats', { lines: contentLines.value.length, sections: sections.value.length }))
const pathCrumbs = computed(() => (meta.value.path ? ['/', ...meta.value.path.split('/').filter(Boolean)] : []))
const modifiedLine = computed(() => {
  if (!meta.value.modifiedAt) return ''
  const when = formatDate(meta.value.modifiedAt)
  return meta.value.modifiedBy ? t('smbconf.meta_modified_by', { when, actor: meta.value.modifiedBy }) : t('smbconf.meta_modified', { when })
})

const validationIssueCount = computed(() => (validation.value ? validation.value.errors.length + validation.value.warnings.length : 0))
const validationTitle = computed(() => {
  const v = validation.value
  if (!v) return ''
  if (!v.ok) return t('smbconf.validation_invalid_title')
  return validationIssueCount.value ? t('smbconf.validation_warnings_title') : t('smbconf.validation_valid_title')
})
const validationSub = computed(() => {
  const v = validation.value
  if (!v) return ''
  const parts = [t('smbconf.validation_shares_parsed', { count: v.shares })]
  parts.push(validationIssueCount.value ? t('smbconf.validation_issues_count', { count: validationIssueCount.value }) : t('smbconf.validation_no_errors'))
  return parts.join(' · ')
})
const validationColor = computed(() => {
  const v = validation.value
  if (!v) return 'var(--text2)'
  if (!v.ok) return 'var(--err-text)'
  return validationIssueCount.value ? 'var(--warn-text)' : 'var(--ok-text)'
})
const validationSoft = computed(() => {
  const v = validation.value
  if (!v) return 'var(--surface2)'
  if (!v.ok) return 'var(--err-soft)'
  return validationIssueCount.value ? 'var(--warn-soft)' : 'var(--ok-soft)'
})
const validationBorder = computed(() => {
  const v = validation.value
  if (!v) return 'var(--border)'
  if (!v.ok) return 'var(--err)'
  return validationIssueCount.value ? 'var(--warn)' : 'var(--ok)'
})
const validationIcon = computed(() => (validation.value && validation.value.ok && !validationIssueCount.value ? 'check' : 'triangle-alert'))
const validationIssues = computed(() => {
  const v = validation.value
  if (!v) return []
  const toIssue = (msg, lvl) => {
    const m = LINE_RE.exec(msg)
    return {
      lvl, msg,
      line: m ? 'L' + m[1] : '—',
      color: lvl === 'error' ? 'var(--err-text)' : 'var(--warn-text)',
      soft: lvl === 'error' ? 'var(--err-soft)' : 'var(--warn-soft)',
      label: lvl === 'error' ? t('smbconf.level_error') : t('smbconf.level_warning'),
    }
  }
  return [...v.errors.map((m) => toIssue(m, 'error')), ...v.warnings.map((m) => toIssue(m, 'warning'))]
})

function formatSize(bytes) {
  if (bytes < 1024) return bytes + ' B'
  if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KB'
  return (bytes / 1024 / 1024).toFixed(1) + ' MB'
}

// ---- CodeMirror: imperative by nature, kept outside Vue's reactivity.
// content stays the single source of truth -- CM's own 'change' event is
// the only thing that ever writes into it from the editor side.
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
    mode: 'properties',
    lineNumbers: true,
    theme: isDark.value ? 'material-darker' : 'default',
    indentUnit: 3,
    styleActiveLine: true,
    lineWrapping: false,
    // Tab goes on to the next control, or the keyboard is stuck in here.
    extraKeys: { Tab: false, 'Shift-Tab': false },
  })
  cm.getInputField().setAttribute('aria-label', t('smbconf.editor_title'))
  // Sizes to the content's own height (short files don't leave a large
  // empty gap below the last line) -- .smbc-editor-host's own
  // min-height/max-height in shell.css keep a tiny file from looking
  // like a broken sliver and cap how tall a huge one can grow before it
  // scrolls instead.
  cm.setSize('100%', '100%')
  cm.on('change', () => {
    const v = cm.getValue()
    if (v !== content.value) content.value = v
  })
}
function jumpToLine(line) {
  if (!cm) return
  cm.setCursor({ line: line - 1, ch: 0 })
  cm.focus()
}
function revert() {
  content.value = originalContent.value
  if (cm) cm.setValue(originalContent.value)
  toast(t('smbconf.reverted_toast'), t('smbconf.reverted_toast_body'), 'info')
}

async function load() {
  try {
    const res = await api.get('/api/v1/samba/conf')
    content.value = res.content
    originalContent.value = res.content
    meta.value = { path: res.path, modifiedAt: res.modified_at, modifiedBy: res.modified_by, note: confNote(res) }
    hash = res.hash
    if (cm) cm.setValue(res.content)
    else { await nextTick(); mountEditor() }
    if (cm) {
      cm.clearHistory() // Ctrl+Z must not bring back what was there before
      content.value = originalContent.value = cm.getValue()
    }
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
}
async function loadBackups() {
  try {
    const res = await api.get('/api/v1/samba/conf/backups')
    backups.value = res.backups || []
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
}

onMounted(() => {
  mq = window.matchMedia('(prefers-color-scheme: dark)')
  mq.addEventListener('change', onSchemeChange)
  load()
  loadBackups()
})
onBeforeUnmount(() => {
  if (mq) mq.removeEventListener('change', onSchemeChange)
  cm = null
})

async function runValidate() {
  validating.value = true
  try {
    const res = await api.post('/api/v1/samba/conf/validate', { content: content.value })
    validation.value = { ...res, ran: formatDate(new Date()) }
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  } finally {
    validating.value = false
  }
}

// Only changes the text in the editor; applying it stays the user's step.
const cleaning = ref(false)
async function cleanComments() {
  cleaning.value = true
  try {
    const before = content.value
    const res = await api.post('/api/v1/samba/conf/clean', { content: before })
    if (content.value !== before) return // typed on meanwhile
    if (res.content === before) {
      toast(t('smbconf.clean_nothing_toast'), '', 'info')
      return
    }
    const removed = before.split('\n').length - res.content.split('\n').length
    cm.setValue(res.content)
    cm.scrollTo(0, 0)
    toast(t('smbconf.clean_toast'), t(removed > 0 ? 'smbconf.clean_toast_body' : 'smbconf.clean_toast_banner', { count: removed }), 'ok')
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  } finally {
    cleaning.value = false
  }
}

const backupsOpen = ref(false)
function closeBackups() { backupsOpen.value = false }

function confirmApply() {
  confirmShow({
    title: t('smbconf.confirm_apply_title'),
    body: t('smbconf.confirm_apply_body'),
    detail: meta.value.path,
    actionLabel: t('smbconf.confirm_apply_action'),
    color: 'var(--brand)', soft: 'var(--brand-soft)',
    icon: 'check',
    onConfirm: applyConf,
  })
}
// Some values only count once the service starts again; Settings and the
// Dashboard carry the button for it.
async function checkRestart() {
  try { await refreshSambaStatus() } catch (e) { return }
  const list = sambaStatus.restart_needed || []
  if (list.length) toast(t('settings.restart_title', { service: list.join(', ') }), t('settings.restart_toast_body'), 'warn')
}
async function applyConf() {
  applying.value = true
  try {
    const res = await api.put('/api/v1/samba/conf', { content: content.value, hash })
    validation.value = { ok: res.ok, shares: res.shares, errors: res.errors, warnings: res.warnings, ran: formatDate(new Date()) }
    toast(t('smbconf.applied_toast'), meta.value.path, 'ok')
    await Promise.all([load(), loadBackups(), checkRestart()])
  } catch (err) {
    if (err.code === 'conf_changed') {
      confirmShow({
        title: t('smbconf.changed_title'),
        body: t('smbconf.changed_body'),
        actionLabel: t('smbconf.changed_action'),
        color: 'var(--warn)', soft: 'var(--warn-soft)', icon: 'history',
        onConfirm: load,
      })
      return
    }
    toast(t('common.error_title'), err.message, 'err')
    if (err.code === 'config_invalid') runValidate()
  } finally {
    applying.value = false
  }
}

function downloadBackup(b) {
  toast(t('smbconf.backup_download_toast'), b.name, 'info')
  window.location.href = `/api/v1/samba/conf/backups/${encodeURIComponent(b.name)}/download`
}

function confirmRestore(b) {
  confirmShow({
    title: t('smbconf.confirm_restore_title', { name: b.name }),
    body: t('smbconf.confirm_restore_body'),
    impact: dirty.value ? t('files.editor_discard_body') : '',
    detail: b.name,
    actionLabel: t('smbconf.restore_button'),
    color: 'var(--warn)', soft: 'var(--warn-soft)',
    icon: 'history',
    onConfirm: () => restoreBackup(b),
  })
}
async function restoreBackup(b) {
  try {
    const res = await api.post(`/api/v1/samba/conf/backups/${encodeURIComponent(b.name)}/restore`)
    toast(t('smbconf.restored_toast'), b.name, 'warn')
    for (const w of res.warnings || []) toast(t('common.error_title'), w, 'err')
    await Promise.all([load(), loadBackups(), checkRestart()])
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
}
</script>

<template>
  <div style="display:flex;flex-direction:column;gap:12px">
    <div class="smbc-toolbar">
      <div class="fb-pathbox">
        <span class="smbc-path-icon">
          <Icon name="file" :size="14" />
        </span>
        <div class="fb-crumbs" :title="meta.path">
          <div v-for="(c, i) in pathCrumbs" :key="i" class="fb-crumb">
            <span class="smbc-crumb" :class="{ last: i === pathCrumbs.length - 1 }">{{ c }}</span>
            <Icon name="chevron-right" :size="12" v-if="i < pathCrumbs.length - 1" stroke="var(--text3)" />
          </div>
        </div>
      </div>
      <button type="button" class="smbc-tool-btn" :disabled="cleaning" :title="t('smbconf.clean_hint')" @click="cleanComments">{{ t('smbconf.clean_button') }}</button>
      <button type="button" class="smbc-tool-btn" @click="backupsOpen = true">{{ t('smbconf.backups_button') }}<span v-if="backups.length" class="smbc-count">{{ backups.length }}</span></button>
      <button type="button" class="smbc-tool-btn" :disabled="validating" @click="runValidate">
        <Icon name="loader-circle" :size="14" v-if="validating" style="animation:spin .8s linear infinite" />
        {{ validating ? t('smbconf.validating_button') : t('smbconf.validate_button') }}
      </button>
      <button type="button" class="smbc-apply-btn" :disabled="!dirty || applying" @click="confirmApply">{{ t('smbconf.apply_button') }}</button>
    </div>

    <div v-if="meta.note" class="openfiles-note">
      <Icon name="info" :size="16" stroke="var(--text3)" />
      <div class="openfiles-note-body">{{ meta.note }}</div>
    </div>

    <div v-if="validation" class="smbc-validation" :style="{ borderColor: validationBorder }">
      <div class="smbc-validation-head" :style="{ background: validationSoft }">
        <Icon :name="validationIcon" :size="16" :stroke="validationColor" />
        <div class="smbc-validation-title" :style="{ color: validationColor }">{{ validationTitle }}</div>
        <div class="smbc-validation-sub">{{ validationSub }}</div>
        <div class="smbc-validation-ran">{{ t('smbconf.validation_ran', { when: validation.ran }) }}</div>
      </div>
      <div v-for="(i, idx) in validationIssues" :key="idx" class="smbc-issue">
        <span class="smbc-issue-lvl" :style="{ background: i.soft, color: i.color }">{{ i.label }}</span>
        <span class="smbc-issue-line">{{ i.line }}</span>
        <span class="smbc-issue-msg">{{ i.msg }}</span>
      </div>
    </div>

    <div class="smbc-grid">
      <div class="smbc-main">
        <div class="smbc-editor-card">
          <div class="smbc-editor-head">
            <div class="smbc-editor-title">{{ t('smbconf.editor_title') }}</div>
            <div class="smbc-editor-stats">{{ editorStats }}</div>
            <span v-if="dirty" class="smbc-unsaved-badge">{{ t('smbconf.unsaved_badge') }}</span>
            <button v-if="dirty" type="button" class="smbc-revert-btn" @click="revert">{{ t('smbconf.revert_button') }}</button>
          </div>
          <div ref="editorHost" class="smbc-editor-host"></div>
        </div>
        <div v-if="modifiedLine" class="fb-note smbc-modified">
          <Icon name="info" :size="16" stroke="var(--text3)" />
          <div class="fb-note-text">{{ modifiedLine }}</div>
        </div>
      </div>

      <div class="smbc-side">
        <div class="card">
          <div class="card-row-head"><div class="card-title">{{ t('smbconf.sections_title') }}</div></div>
          <button v-for="sec in sections" :key="sec.line" type="button" class="smbc-section-row" @click="jumpToLine(sec.line)">
            <span class="smbc-section-name" :style="{ color: sec.raw.toLowerCase() === '[global]' ? 'var(--brand-text)' : 'var(--text)' }">{{ sec.raw }}</span>
            <span class="smbc-section-line">L{{ sec.line }}</span>
          </button>
        </div>

        <div class="card smbc-safety-card">
          <div class="smbc-safety-title">{{ t('smbconf.safety_title') }}</div>
          <div v-for="n in [1, 2, 3, 4]" :key="n" class="smbc-safety-row">
            <Icon name="check" :size="14" bold stroke="var(--ok)" />
            <span class="smbc-safety-text">{{ t('smbconf.safety_' + n) }}</span>
          </div>
        </div>
      </div>
    </div>

    <!-- Backups: a side panel, so the editor stays in view -->
    <div v-if="backupsOpen" v-modal="closeBackups" class="drawer-overlay">
      <div class="drawer" :aria-label="t('smbconf.backups_title')">
        <div class="drawer-head">
          <div style="flex:1;min-width:0">
            <div class="drawer-title">{{ t('smbconf.backups_title') }}</div>
            <div class="drawer-sub">{{ t('smbconf.backups_panel_sub', { n: settings.conf_backup_keep || 20 }) }}</div>
          </div>
          <button type="button" class="editor-modal-close" data-autofocus :title="t('files.editor_close')" @click="closeBackups">
            <Icon name="x" :size="14" />
          </button>
        </div>
        <div class="drawer-body">
          <div v-if="!backups.length" class="smbc-empty-note">{{ t('smbconf.backups_empty') }}</div>
          <div v-for="b in backups" :key="b.name" class="smbc-backup-row">
            <div style="flex:1;min-width:0">
              <div class="smbc-backup-when">{{ formatDate(b.when) }}</div>
              <div class="smbc-backup-meta" :title="b.name">{{ formatSize(b.size) }} · {{ b.name }}</div>
            </div>
            <button type="button" class="smbc-backup-btn icon" :title="t('smbconf.backup_download_title', { name: b.name })" @click="downloadBackup(b)">
              <Icon name="download" :size="14" />
            </button>
            <button type="button" class="smbc-backup-btn" @click="confirmRestore(b)">{{ t('smbconf.restore_button') }}</button>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
