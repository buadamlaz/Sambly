<script setup>
import { reactive, ref, computed, watch, onBeforeUnmount } from 'vue'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useConfirm } from '../confirm'
import { useSettings } from '../settings'
import { sambaStatus } from '../samba'
import { useUnsaved } from '../unsaved'
import Toggle from './Toggle.vue'

const { t } = useI18n()
const { show: confirmShow } = useConfirm()
const { raw: settingsRaw } = useSettings()

const props = defineProps({
  editShare: { type: Object, default: null },
  users: { type: Array, required: true },
  groups: { type: Array, required: true },
  existingNames: { type: Array, required: true },
  allowedDirs: { type: Array, required: true },
  // Pre-fills the path step when creating a new share from elsewhere (the
  // Files screen's "Share this folder/file" action) -- ignored in edit
  // mode, where the path already comes from editShare.
  initialPath: { type: String, default: '' },
})
const emit = defineEmits(['close', 'saved'])

const isEdit = computed(() => !!props.editShare)

function splitValidUsers(list) {
  const users = [], groups = []
  for (const entry of list || []) {
    if (entry.startsWith('@')) groups.push(entry.slice(1))
    else users.push(entry)
  }
  return { users, groups }
}
const initialAccess = splitValidUsers(props.editShare?.valid_users)

// Per-row role ('read' | 'rw'), keyed the same way accessRows below keys
// each row ('u'+username, 'g'+groupname). A row's role only needs to
// travel to the API when it *overrides* the share's blanket read_only
// default (see submit()'s read_users/write_users split), so the default
// here just mirrors that blanket setting -- unless smb.conf already has
// this exact entry in its read list/write list (edit mode), which wins.
function initialRoleFor(key, rawEntry, ro) {
  const writeUsers = props.editShare?.write_users || []
  const readUsers = props.editShare?.read_users || []
  if (writeUsers.includes(rawEntry)) return 'rw'
  if (readUsers.includes(rawEntry)) return 'read'
  return ro ? 'read' : 'rw'
}
const initialRo = props.editShare?.read_only ?? false
const initialRoles = {}
for (const u of initialAccess.users) initialRoles['u' + u] = initialRoleFor('u' + u, u, initialRo)
for (const g of initialAccess.groups) initialRoles['g' + g] = initialRoleFor('g' + g, '@' + g, initialRo)

const step = ref(0)
const w = reactive({
  name: props.editShare?.name || '',
  path: props.editShare?.path || props.initialPath || '',
  comment: props.editShare?.comment || '',
  ro: initialRo,
  browseable: props.editShare?.browseable ?? true,
  guest: props.editShare?.guest ?? false,
  users: initialAccess.users,
  groups: initialAccess.groups,
  roles: initialRoles,
  // Settings > Files & shares' "Share defaults" only ever pre-fills a
  // *new* share -- editShare's own real values always win when editing
  // an existing one, and a fixed fallback covers the moment before
  // settings.js's own load() resolves.
  mode: (props.editShare?.mode || settingsRaw.value.share_default_dir_mask || '0770').slice(-3).padStart(3, '0'),
  recycle: props.editShare?.recycle ?? (settingsRaw.value.share_default_recycle !== 'false'),
  audit: props.editShare?.audit ?? true,
  veto: props.editShare?.veto ?? (settingsRaw.value.share_default_veto !== 'false'),
})

// Snapshotted once, right after w's real starting values are set (its
// prefilled initialPath included -- that's the starting state, not
// something the admin entered) -- an accidental backdrop click or the
// close button should only warn once something has actually changed.
const initialSnapshot = JSON.stringify(w)
const dirty = computed(() => JSON.stringify(w) !== initialSnapshot)
useUnsaved(() => dirty.value, () => emit('close'))

// Fixed 3-letter tags, not name-derived initials, so the
// icon always distinguishes a user from a group at a glance regardless
// of what the name happens to start with.
function badgeLabel(kind) {
  return kind === 'group' ? 'GRP' : 'USR'
}
function badgeFor(kind) {
  return kind === 'group'
    ? { soft: 'var(--surface3)', color: 'var(--ram-text)' }
    : { soft: 'var(--brand-soft)', color: 'var(--brand-text)' }
}

const stepLabels = computed(() => [
  t('shares.wizard_step_general'), t('shares.wizard_step_access'), t('shares.wizard_step_permissions'),
  t('shares.wizard_step_advanced'), t('shares.wizard_step_review'),
])
// New files get the site's default mask, never more than the share's mode
// allows. An existing share keeps its own until its mode is changed.
const initialMode = w.mode
const createMask = computed(() => {
  const mode = parseInt(w.mode || '0', 8)
  let mask = parseInt(settingsRaw.value.share_default_create_mask || '660', 8)
  if (isEdit.value && w.mode === initialMode) mask = parseInt(props.editShare.create_mask || w.mode, 8)
  return '0' + (mask & mode & 0o777).toString(8).padStart(3, '0')
})
const steps = computed(() => stepLabels.value.map((label, i) => ({
  label,
  bar: i <= step.value ? 'var(--brand)' : 'var(--border2)',
  color: i === step.value ? 'var(--brand-text)' : i < step.value ? 'var(--text2)' : 'var(--text3)',
  weight: i === step.value ? '800' : '600',
  go: () => { if (i < step.value) step.value = i },
})))

// Mirrors the design's own live-sanitizing name field (see UsersView.vue:
// sanitizeUnixNameInput) -- writes event.target.value directly so a fast
// keystroke can't slip past Vue's v-model DOM-sync skip-while-focused
// optimization. Share names allow mixed case (clients see this name),
// unlike a Unix account/group name.
function onNameInput(e) {
  const clean = e.target.value.replace(/[^A-Za-z0-9_-]/g, '').slice(0, 32)
  e.target.value = clean
  w.name = clean
}
function onModeInput(e) {
  const clean = e.target.value.replace(/[^0-7]/g, '').slice(0, 3)
  e.target.value = clean
  w.mode = clean
}

const nameTrimmed = computed(() => w.name.trim())
const nameTaken = computed(() => !isEdit.value && props.existingNames.includes(nameTrimmed.value.toLowerCase()))
const nameValid = computed(() => /^[A-Za-z0-9_-]{1,32}$/.test(nameTrimmed.value) && !nameTaken.value)
const nameHint = computed(() => {
  if (nameTaken.value) return t('shares.wizard_name_hint_taken', { name: nameTrimmed.value })
  if (!w.name) return t('shares.wizard_name_hint_default')
  return t('shares.wizard_name_hint_mount', { name: nameTrimmed.value })
})

function pathIsAllowed(p) {
  const clean = (p || '').trim()
  if (!clean.startsWith('/')) return false
  return props.allowedDirs.some((root) => {
    const r = root.replace(/\/+$/, '')
    return clean === r || clean.startsWith(r + '/')
  })
}
const pathValid = computed(() => pathIsAllowed(w.path))
// smb.conf reads a backslash at the end of a line as "continued below".
const textInvalid = computed(() => w.path.trim().endsWith('\\') || w.comment.trim().endsWith('\\'))
const pathIsRoot = computed(() => props.allowedDirs.some((d) => d.replace(/\/+$/, '') === w.path.trim().replace(/\/+$/, '')))

// Live existence check so the path hint can say whether this folder
// already exists or will be created (EnsureShareRoot creates it via
// MkdirAll if missing, or chmods it in place if it's already there --
// internal/samba/smbconf.go). Debounced and sequence-guarded: only the
// most recently *sent* check may write pathCheck, so a fast typist never
// sees a stale response for an earlier path overwrite a newer one.
const pathIsSystem = ref(false)
const pathCheck = ref('idle') // 'idle' | 'checking' | 'dir' | 'missing' | 'file'
let pathCheckTimer = null
let pathCheckSeq = 0
// allowedDirs can arrive after the first characters were typed.
watch([() => w.path, () => props.allowedDirs], ([p]) => {
  clearTimeout(pathCheckTimer)
  if (!pathIsAllowed(p)) { pathCheck.value = 'idle'; return }
  pathCheck.value = 'checking'
  const seq = ++pathCheckSeq
  pathCheckTimer = setTimeout(async () => {
    try {
      const entry = await api.get(`/api/v1/files/stat?path=${encodeURIComponent(p.trim())}`)
      if (seq !== pathCheckSeq) return
      pathCheck.value = entry.is_dir ? 'dir' : 'file'
      pathIsSystem.value = entry.system_dir
    } catch (err) {
      if (seq === pathCheckSeq) pathCheck.value = err.status === 404 ? 'missing' : 'idle'
    }
  }, 350)
}, { immediate: true })
onBeforeUnmount(() => clearTimeout(pathCheckTimer))

const pathConflict = computed(() => pathValid.value && pathCheck.value === 'file')
const pathHint = computed(() => {
  if (!pathValid.value) return t('shares.wizard_path_hint_invalid', { dirs: props.allowedDirs.join(', ') })
  if (pathCheck.value === 'checking') return t('shares.wizard_path_hint_checking')
  if (pathCheck.value === 'dir') return t(pathIsRoot.value ? 'shares.wizard_path_hint_root' : pathIsSystem.value ? 'shares.wizard_path_hint_system' : 'shares.wizard_path_hint_exists')
  if (pathCheck.value === 'missing') return t('shares.wizard_path_hint_will_create')
  if (pathCheck.value === 'file') return t('shares.wizard_path_hint_conflict_file')
  return t('shares.wizard_path_hint_valid')
})

// ---- Access step ----
const accessQuery = ref('')
// A guest share may do without: everyone can connect then.
const accessOk = computed(() => w.guest || w.users.length + w.groups.length > 0)
const suggestions = computed(() => {
  const q = accessQuery.value.trim().toLowerCase().replace(/^@/, '')
  if (!q) return []
  const userCands = props.users
    .filter((u) => u.enabled && !w.users.includes(u.username) && u.username.toLowerCase().includes(q))
    .map((u) => ({ name: u.username, kind: 'user', hint: t('shares.wizard_access_hint_user') }))
  const groupCands = props.groups
    .filter((g) => !w.groups.includes(g.name) && g.name.toLowerCase().includes(q))
    .map((g) => ({ name: g.name, kind: 'group', hint: t('shares.wizard_access_hint_group', { count: g.members.length }) }))
  return userCands.concat(groupCands).slice(0, 5)
})
function addCandidate(c) {
  const key = (c.kind === 'group' ? 'g' : 'u') + c.name
  w.roles[key] = w.ro ? 'read' : 'rw'
  if (c.kind === 'group') w.groups.push(c.name)
  else w.users.push(c.name)
  accessQuery.value = ''
}
const accessRows = computed(() => [
  ...w.users.map((u) => ({
    key: 'u' + u, name: u, kind: 'user',
    remove: () => { w.users = w.users.filter((x) => x !== u); delete w.roles['u' + u] },
  })),
  ...w.groups.map((g) => ({
    key: 'g' + g, name: '@' + g, kind: 'group',
    remove: () => { w.groups = w.groups.filter((x) => x !== g); delete w.roles['g' + g] },
  })),
])
function setRole(key, role) { w.roles[key] = role }
// Each row's role only becomes a real "read list"/"write list" entry
// when it *overrides* the share's blanket read_only default -- a row
// matching the blanket setting needs no override at all. Real Samba
// semantics: "write list" grants write to specific members of an
// otherwise read-only share; "read list" restricts specific members of
// an otherwise writable share. Both are entirely inert unless they
// differ from the blanket default, so an untouched wizard emits neither.
const accessOverrides = computed(() => {
  const readUsers = [], writeUsers = []
  for (const row of accessRows.value) {
    const role = w.roles[row.key] || (w.ro ? 'read' : 'rw')
    if (role === 'rw' && w.ro) writeUsers.push(row.name)
    else if (role === 'read' && !w.ro) readUsers.push(row.name)
  }
  return { readUsers, writeUsers }
})
const flags = computed(() => [
  { id: 'ro', label: t('shares.wizard_flag_readonly'), on: w.ro, toggle: () => { w.ro = !w.ro } },
  { id: 'browse', label: t('shares.wizard_flag_browseable'), on: w.browseable, toggle: () => { w.browseable = !w.browseable } },
  { id: 'guest', label: t('shares.wizard_flag_guest'), on: w.guest, toggle: () => { w.guest = !w.guest } },
])

// ---- Permissions step ----
function bitsForDigit(d) {
  const n = Number(d)
  return { r: !!(n & 4), w: !!(n & 2), x: !!(n & 1) }
}
function toggleBit(classIndex, bit) {
  const bitValue = { r: 4, w: 2, x: 1 }[bit]
  const digits = w.mode.padStart(3, '0').split('')
  const n = Number(digits[classIndex])
  digits[classIndex] = String((n & bitValue) ? (n & ~bitValue) : (n | bitValue))
  w.mode = digits.join('')
}
const matrixRows = computed(() => {
  const digits = w.mode.padStart(3, '0')
  const classes = [
    { key: 'owner', label: t('shares.wizard_mode_owner'), who: t('shares.wizard_mode_owner_who') },
    { key: 'group', label: t('shares.wizard_mode_group'), who: t('shares.wizard_mode_group_who') },
    { key: 'other', label: t('shares.wizard_mode_other'), who: t('shares.wizard_mode_other_who') },
  ]
  return classes.map((c, i) => ({
    ...c,
    cells: ['r', 'w', 'x'].map((bit) => ({ bit, on: bitsForDigit(digits[i])[bit], toggle: () => toggleBit(i, bit) })),
  }))
})
const explainText = computed(() => {
  const digits = w.mode.padStart(3, '0')
  const describe = (d) => {
    const b = bitsForDigit(d)
    const parts = [b.r && t('shares.wizard_mode_read'), b.w && t('shares.wizard_mode_write'), b.x && t('shares.wizard_mode_execute')].filter(Boolean)
    return parts.length ? parts.join(', ') : t('shares.wizard_mode_none')
  }
  return `${t('shares.wizard_mode_owner')}: ${describe(digits[0])} · ${t('shares.wizard_mode_group')}: ${describe(digits[1])} · ${t('shares.wizard_mode_other')}: ${describe(digits[2])}`
})

// ---- Advanced step ----
// Same list as internal/samba: FullAuditSuccessOps.
const AUDIT_OPS = 'mkdirat renameat unlinkat pwrite_send'
// [global] already audits every share, this one included.
const auditAll = computed(() => !!sambaStatus.file_audit_all)
const advancedItems = computed(() => [
  { id: 'recycle', label: t('shares.wizard_adv_recycle_label'), body: t('shares.wizard_adv_recycle_body'), conf: 'vfs objects = recycle', on: w.recycle, toggle: () => { w.recycle = !w.recycle } },
  { id: 'audit', label: t('shares.wizard_adv_audit_label'), body: t(auditAll.value ? 'shares.wizard_adv_audit_all' : 'shares.wizard_adv_audit_body'), conf: 'full_audit:success = ' + AUDIT_OPS, on: w.audit, toggle: () => { w.audit = !w.audit } },
  { id: 'veto', label: t('shares.wizard_adv_veto_label'), body: t('shares.wizard_adv_veto_body'), conf: 'veto files = /.DS_Store/Thumbs.db/', on: w.veto, toggle: () => { w.veto = !w.veto } },
])

// ---- Review step ----
const warnings = computed(() => {
  const list = []
  if (w.guest && !w.ro) list.push({ id: 'w1', title: t('shares.warn_writable_guest_title'), body: t('shares.warn_writable_guest_body'), color: 'var(--err)', soft: 'var(--err-soft)' })
  if (bitsForDigit(w.mode.padStart(3, '0')[2]).w) list.push({ id: 'w2', title: t('shares.warn_world_writable_title', { mode: w.mode }), body: t('shares.warn_world_writable_body'), color: 'var(--err)', soft: 'var(--err-soft)' })
  const group = bitsForDigit(w.mode.padStart(3, '0')[1])
  if (!group.r || !group.x) list.push({ id: 'w5', title: t('shares.warn_group_closed_title', { mode: w.mode }), body: t('shares.warn_group_closed_body'), color: 'var(--err)', soft: 'var(--err-soft)' })
  else if (!group.w && (!w.ro || accessOverrides.value.writeUsers.length)) list.push({ id: 'w5', title: t('shares.warn_group_readonly_title', { mode: w.mode }), body: t('shares.warn_group_readonly_body'), color: 'var(--warn)', soft: 'var(--warn-soft)' })
  if (w.browseable && w.guest) list.push({ id: 'w3', title: t('shares.warn_guest_browseable_title'), body: t('shares.warn_guest_browseable_body'), color: 'var(--warn)', soft: 'var(--warn-soft)' })
  if (!w.audit && !auditAll.value) list.push({ id: 'w4', title: t('shares.warn_audit_disabled_title'), body: t('shares.warn_audit_disabled_body'), color: 'var(--warn)', soft: 'var(--warn-soft)' })
  return list
})
const preview = computed(() => {
  const lines = [`[${w.name || 'ShareName'}]`, `   path = ${w.path}`]
  if (w.comment) lines.push(`   comment = ${w.comment}`)
  lines.push(`   browseable = ${w.browseable ? 'yes' : 'no'}`, `   read only = ${w.ro ? 'yes' : 'no'}`)
  if (w.guest) lines.push('   guest ok = yes')
  if (w.users.length + w.groups.length) lines.push(`   valid users = ${w.users.concat(w.groups.map((g) => '@' + g)).concat(w.guest ? ['nobody'] : []).join(', ')}`)
  if (accessOverrides.value.readUsers.length) lines.push(`   read list = ${accessOverrides.value.readUsers.join(', ')}`)
  if (accessOverrides.value.writeUsers.length) lines.push(`   write list = ${accessOverrides.value.writeUsers.join(', ')}`)
  const digits = w.mode.padStart(3, '0')
  lines.push(`   create mask = ${createMask.value}`, `   directory mask = 0${digits}`)
  // Same rules as internal/samba: renderShare.
  const kept = props.editShare?.kept || {}
  const line = (key, value) => lines.push(`   ${key} = ${kept[key] || value}`)
  const own = props.editShare?.vfs_other || []
  const other = own.length ? own : (sambaStatus.vfs_global || [])
  if (w.recycle || w.audit || own.length) {
    lines.push('   vfs objects = ' + [...(w.recycle ? ['recycle'] : []), ...other, ...(w.audit || auditAll.value ? ['full_audit'] : [])].join(' '))
  }
  if (w.recycle) {
    line('recycle:directory_mode', '0770')
    line('recycle:subdir_mode', '0770')
    line('recycle:keeptree', 'yes')
    line('recycle:versions', 'yes')
  }
  if (w.audit) line('full_audit:success', AUDIT_OPS)
  if (w.veto) {
    line('veto files', '/.DS_Store/Thumbs.db/')
    line('delete veto files', 'yes')
  }
  for (const l of props.editShare?.extra || []) lines.push('   ' + l)
  return lines.join('\n')
})

// ---- Navigation / submit ----
const blocked = computed(() => {
  if (step.value === 0) return !(nameValid.value && pathValid.value) || pathConflict.value || textInvalid.value
  if (step.value === 1) return !accessOk.value
  if (step.value === 2) return w.mode.length !== 3
  return false
})
const status = computed(() => {
  if (step.value === 0 && !dirty.value) return ''
  if (step.value === 0 && !nameValid.value) return t('shares.wizard_status_name_required')
  if (step.value === 0 && !pathValid.value) return t('shares.wizard_status_path_required')
  if (step.value === 0 && textInvalid.value) return t('shares.wizard_status_backslash')
  if (step.value === 0 && pathConflict.value) return t('shares.wizard_status_path_conflict_file')
  if (step.value === 1 && !accessOk.value) return t('shares.wizard_status_access_required')
  if (step.value === 2 && w.mode.length !== 3) return t('shares.wizard_status_mode_required')
  if (step.value === 4 && warnings.value.length) return t('shares.wizard_status_warning_count', { count: warnings.value.length })
  return ''
})
const submitError = ref(null)
const saving = ref(false)

function requestClose() {
  if (!dirty.value) { emit('close'); return }
  confirmShow({
    title: t('shares.wizard_discard_title'),
    body: t('shares.wizard_discard_body'),
    actionLabel: t('shares.wizard_discard_action'),
    color: 'var(--err)', soft: 'var(--err-soft)', icon: 'x',
    onConfirm: () => emit('close'),
  })
}
function back() {
  if (step.value === 0) requestClose()
  else step.value -= 1
}
async function goNext() {
  if (blocked.value) return
  if (step.value === 4) {
    await submit()
  } else {
    step.value += 1
  }
}
async function submit() {
  submitError.value = null
  saving.value = true
  const body = {
    name: nameTrimmed.value, path: w.path.trim(), comment: w.comment.trim(),
    browseable: w.browseable, read_only: w.ro, guest: w.guest,
    valid_users: w.users.concat(w.groups.map((g) => '@' + g)),
    read_users: accessOverrides.value.readUsers, write_users: accessOverrides.value.writeUsers,
    rev: props.editShare?.rev, mode: w.mode.padStart(3, '0'), create_mask: createMask.value, recycle: w.recycle, audit: w.audit, veto: w.veto,
  }
  try {
    const res = isEdit.value
      ? await api.put(`/api/v1/samba/shares/${encodeURIComponent(props.editShare.name)}`, body)
      : await api.post('/api/v1/samba/shares', body)
    emit('saved', res)
  } catch (err) {
    submitError.value = err
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div class="modal-overlay" v-modal="requestClose">
    <div class="wizard-card">
      <div class="wizard-header">
        <div class="wizard-header-row">
          <div class="wizard-title">{{ isEdit ? t('shares.wizard_title_edit', { name: editShare.name }) : t('shares.wizard_title_create') }}</div>
          <button type="button" class="wizard-close" :title="t('common.close')" :aria-label="t('common.close')" @click="requestClose">
            <Icon name="x" :size="14" />
          </button>
        </div>
        <div class="wizard-steps">
          <div v-for="(st, i) in steps" :key="i" class="wizard-step" :tabindex="i < step ? 0 : -1" @click="st.go" @keydown.enter="st.go">
            <div class="wizard-step-bar" :style="{ background: st.bar }"></div>
            <div class="wizard-step-label" :style="{ fontWeight: st.weight, color: st.color }">{{ st.label }}</div>
          </div>
        </div>
      </div>

      <div class="wizard-body" :class="{ suggesting: step === 1 && suggestions.length }">
        <template v-if="step === 0">
          <label class="field">
            <span>{{ t('shares.wizard_name_label') }}</span>
            <input :value="w.name" @input="onNameInput" :placeholder="t('shares.wizard_name_placeholder')" autocomplete="off" spellcheck="false" :disabled="isEdit">
            <span class="field-hint" :style="{ color: nameTaken ? 'var(--err-text)' : 'var(--text3)' }">{{ nameHint }}</span>
          </label>
          <label class="field">
            <span>{{ t('shares.wizard_path_label') }}</span>
            <input v-model="w.path" :placeholder="(allowedDirs[0] || '/srv').replace(/\/+$/, '') + '/' + t('shares.wizard_name_placeholder').toLowerCase()" autocomplete="off" spellcheck="false">
            <span class="field-hint" :style="{ color: pathConflict ? 'var(--err-text)' : pathValid ? 'var(--ok-text)' : 'var(--text3)' }">{{ pathHint }}</span>
          </label>
          <label class="field">
            <span>{{ t('shares.wizard_desc_label') }} <span style="color:var(--text3);font-weight:600">{{ t('shares.wizard_desc_sub') }}</span></span>
            <input v-model="w.comment" :placeholder="t('shares.wizard_desc_placeholder')">
          </label>
        </template>

        <template v-else-if="step === 1">
          <div class="ug-suggest-wrap" style="max-width:none">
            <input v-model="accessQuery" type="text" autocomplete="off" :placeholder="t('shares.wizard_access_placeholder')" :aria-label="t('shares.wizard_access_placeholder')" @keydown.enter.prevent="suggestions.length && addCandidate(suggestions[0])">
            <div v-if="suggestions.length" class="ug-suggest-list">
              <button type="button" v-for="sg in suggestions" :key="sg.kind + sg.name" class="ug-suggest-item" @click="addCandidate(sg)">
                <div class="wizard-access-badge" :style="{ background: badgeFor(sg.kind).soft, color: badgeFor(sg.kind).color }">{{ badgeLabel(sg.kind) }}</div>
                <div style="flex:1;min-width:0">
                  <div>{{ sg.kind === 'group' ? '@' + sg.name : sg.name }}</div>
                  <div style="font-size:10.5px;font-weight:600;color:var(--text3)">{{ sg.hint }}</div>
                </div>
                <span class="ug-suggest-add">{{ t('shares.wizard_access_add') }}</span>
              </button>
            </div>
          </div>
          <div class="wizard-access-list">
            <div v-for="row in accessRows" :key="row.key" class="wizard-access-row">
              <div class="wizard-access-badge" :style="{ background: badgeFor(row.kind).soft, color: badgeFor(row.kind).color }">{{ badgeLabel(row.kind) }}</div>
              <div class="wizard-access-name">{{ row.name }}</div>
              <div class="wizard-access-role" role="group" :aria-label="t('shares.wizard_role_aria', { name: row.name })">
                <button type="button" :class="{ active: (w.roles[row.key] || (w.ro ? 'read' : 'rw')) === 'read' }" :aria-pressed="(w.roles[row.key] || (w.ro ? 'read' : 'rw')) === 'read'" @click="setRole(row.key, 'read')">{{ t('shares.wizard_role_read') }}</button>
                <button type="button" :class="{ active: (w.roles[row.key] || (w.ro ? 'read' : 'rw')) === 'rw' }" :aria-pressed="(w.roles[row.key] || (w.ro ? 'read' : 'rw')) === 'rw'" @click="setRole(row.key, 'rw')">{{ t('shares.wizard_role_rw') }}</button>
              </div>
              <button type="button" class="wizard-access-remove" :title="t('common.remove', { name: row.name })" :aria-label="t('common.remove', { name: row.name })" @click="row.remove">
                <Icon name="x" :size="14" />
              </button>
            </div>
            <div v-if="!accessRows.length" class="wizard-access-empty">{{ t(w.guest ? 'shares.wizard_access_empty_guest' : 'shares.wizard_access_empty') }}</div>
          </div>
          <div class="wizard-options">
            <div v-for="f in flags" :key="f.id" class="settings-item-row">
              <div style="flex:1;min-width:0"><div class="settings-item-label">{{ f.label }}</div></div>
              <Toggle :on="f.on" :label="f.label" @click="f.toggle" />
            </div>
          </div>
        </template>

        <template v-else-if="step === 2">
          <div style="display:flex;align-items:center;gap:10px">
            <div style="font-size:11.5px;font-weight:700;color:var(--text2);flex:1">{{ t('shares.wizard_mode_title') }}</div>
            <input :value="w.mode" @input="onModeInput" maxlength="3" :aria-label="t('shares.wizard_mode_title')" class="settings-text-input settings-text-mono" style="width:62px;flex:none;text-align:center">
          </div>
          <div class="wizard-matrix">
            <div class="wizard-matrix-head">
              <div>{{ t('shares.wizard_mode_class') }}</div>
              <span>{{ t('shares.wizard_mode_read') }}</span><span>{{ t('shares.wizard_mode_write') }}</span><span>{{ t('shares.wizard_mode_execute') }}</span>
            </div>
            <div v-for="m in matrixRows" :key="m.key" class="wizard-matrix-row">
              <div>
                <div class="wizard-matrix-class">{{ m.label }}</div>
                <div class="wizard-matrix-who">{{ m.who }}</div>
              </div>
              <div v-for="c in m.cells" :key="c.bit" class="wizard-matrix-cell">
                <button type="button" class="wizard-matrix-btn" :class="{ on: c.on }" :aria-pressed="c.on" :aria-label="m.label + ': ' + t({ r: 'shares.wizard_mode_read', w: 'shares.wizard_mode_write', x: 'shares.wizard_mode_execute' }[c.bit])" @click="c.toggle"></button>
              </div>
            </div>
            <div class="wizard-matrix-explain">{{ explainText }}</div>
          </div>
        </template>

        <template v-else-if="step === 3">
          <div class="wizard-options">
            <div v-for="a in advancedItems" :key="a.id" class="settings-item-row">
              <div style="flex:1;min-width:0">
                <div class="settings-item-label">{{ a.label }}</div>
                <div class="settings-item-body">{{ a.body }}</div>
                <div class="wizard-advanced-conf">{{ a.conf }}</div>
              </div>
              <Toggle :on="a.on" :label="a.label" @click="a.toggle" />
            </div>
          </div>
        </template>

        <template v-else-if="step === 4">
          <div v-if="warnings.length" style="display:flex;flex-direction:column;gap:8px">
            <div v-for="wr in warnings" :key="wr.id" class="wizard-warning" :style="{ background: wr.soft, border: '1px solid ' + wr.color }">
              <Icon name="triangle-alert" :size="16" :stroke="wr.color" />
              <div style="font-size:11.5px;font-weight:600;color:var(--text2);line-height:1.55"><span style="font-weight:800" :style="{ color: wr.color.replace(')', '-text)') }">{{ wr.title }}</span> — {{ wr.body }}</div>
            </div>
          </div>
          <div>
            <div class="wizard-preview-label">{{ t('shares.wizard_preview_label') }}</div>
            <pre class="wizard-preview">{{ preview }}</pre>
          </div>
          <div class="modal-form-note">
            <Icon name="info" :size="16" stroke="var(--info)" />
            <span>{{ t('shares.wizard_apply_notice') }}</span>
          </div>
          <div v-if="submitError" class="form-error" role="alert" style="margin-top:0">
            <Icon name="circle-alert" :size="16" stroke="var(--err)" />
            <div>
              <div class="title">{{ t('common.error_title') }}</div>
              <div class="body">{{ submitError.message }}</div>
            </div>
          </div>
        </template>
      </div>

      <div class="wizard-footer">
        <button type="button" class="btn btn-secondary" @click="back">{{ step === 0 ? t('app.cancel') : t('shares.wizard_back') }}</button>
        <div style="flex:1"></div>
        <div class="wizard-status" :style="{ color: step === 4 ? 'var(--warn-text)' : 'var(--err-text)' }">{{ status }}</div>
        <button type="button" class="btn btn-primary" :disabled="blocked || saving" @click="goNext">
          {{ step === 4 ? (isEdit ? t('shares.wizard_save_submit') : t('shares.wizard_create_submit')) : t('shares.wizard_continue') }}
        </button>
      </div>
    </div>
  </div>
</template>
