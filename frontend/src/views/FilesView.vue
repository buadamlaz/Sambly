<script setup>
import { ref, computed, nextTick, watch, onBeforeUnmount, onMounted, onUnmounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useToast } from '../toast'
import { useConfirm } from '../confirm'
import { useContextMenu } from '../contextmenu'
import { useSettings } from '../settings'
import { pref, setPref } from '../prefs'
import { sambaStatus, refreshSambaStatus } from '../samba'
import { formatSize, safeName } from '../format'
import { once } from '../busy'
import LoadState from '../components/LoadState.vue'
import { anyModalOpen } from '../modal'
import ShareWizard from '../components/ShareWizard.vue'
import TextEditorModal from '../components/TextEditorModal.vue'

const { t } = useI18n()
const { show: toast } = useToast()
const { show: confirmShow } = useConfirm()
const { show: showCtx, hide: hideCtx } = useContextMenu()
const { formatDate, defaultView, defaultShowHidden } = useSettings()
const route = useRoute()
const router = useRouter()

const ICONS = { dir: 'folder', file: 'file', code: 'file-code', img: 'image', arc: 'file-archive', xls: 'file-spreadsheet', pdf: 'file-text' }
const EXT = {
  img: ['jpg', 'jpeg', 'png', 'gif', 'webp', 'svg', 'bmp', 'ico'],
  arc: ['zip', 'tar', 'gz', 'tgz', 'rar', '7z', 'bz2', 'xz'],
  xls: ['xls', 'xlsx', 'csv', 'ods'],
  code: ['sh', 'yml', 'yaml', 'md', 'txt', 'json', 'js', 'ts', 'vue', 'go', 'py', 'html', 'css', 'conf', 'ini', 'log'],
}
const CATCOLOR = { dir: 'var(--brand)', img: 'var(--ram)', arc: 'var(--warn)', xls: 'var(--stor)', code: 'var(--net)', pdf: 'var(--err)', file: 'var(--text3)' }

function extOf(name) {
  const i = name.lastIndexOf('.')
  return i > 0 ? name.slice(i + 1).toLowerCase() : ''
}
function categoryOf(e) {
  if (e.is_dir) return 'dir'
  const ext = extOf(e.name)
  if (ext === 'pdf') return 'pdf'
  for (const [cat, list] of Object.entries(EXT)) if (list.includes(ext)) return cat
  return 'file'
}
function iconFor(e) {
  const cat = categoryOf(e)
  return { icon: ICONS[cat] || ICONS.file, color: CATCOLOR[cat] || CATCOLOR.file }
}
function modeColor(mode, link) {
  if (link) return 'var(--text3)' // a link's own mode means nothing
  if (mode === '0777') return 'var(--err-text)'
  if (mode && mode.endsWith('7')) return 'var(--warn-text)'
  return 'var(--text3)'
}

const cwd = ref('/')
// "/" as a mere list of the allowed folders: nothing can be created in it.
const isList = ref(true)
const parentPath = ref(null)
const entries = ref([])
const shareNameHere = ref('')
const query = ref('')

// Both are personal once set, like the theme (prefs.js): an admin changing
// the site default in Settings later never silently overrides a choice
// someone already made here.
const view = ref(pref('files_view') || defaultView.value)
const showHidden = ref((pref('files_hidden') || defaultShowHidden.value) === 'true')
function setView(v) {
  view.value = v
  setPref('files_view', v)
}
function toggleShowHidden() {
  showHidden.value = !showHidden.value
  sel.value = []
  setPref('files_hidden', String(showHidden.value))
}

const sel = ref([])
const sortBy = ref('name')
const sortDesc = ref(false)
const uploads = ref([])
const archiveOps = ref([])
let archiveOpSeq = 0
const clip = ref(null)
const renamingPath = ref(null)
const renameValue = ref('')
const shares = ref([])
const usersForWizard = ref([])
const groupsForWizard = ref([])
const wizardOpen = ref(false)
const wizardEditShare = ref(null)
const wizardInitialPath = ref('')
const propsItem = ref(null)
const newFolderOpen = ref(false)
const newFolderName = ref('')
const permItems = ref(null)
const permMode = ref('')
const permOwner = ref('')
const fileInputEl = ref(null)
const folderInputEl = ref(null)
const filterEl = ref(null)
const dragOver = ref(false)
const upMenuOpen = ref(false)
const keysOpen = ref(false)
let selectAnchor = null
const isMac = /Mac|iPod|iPhone|iPad/.test(navigator.platform)
const modKey = isMac ? '⌘' : 'Ctrl+'
const modKeyBadge = isMac ? '⌘' : 'Ctrl'

// The keyboard-shortcuts popup mirrors onGlobalKeydown below exactly, so
// this list can never drift out of sync with what actually works.
const shortcuts = computed(() => [
  { id: 'open', label: t('files.shortcut_open'), keys: ['⏎'] },
  { id: 'find', label: t('files.shortcut_filter'), keys: [modKeyBadge, 'F'] },
  { id: 'sel', label: t('files.shortcut_select_all'), keys: [modKeyBadge, 'A'] },
  { id: 'copy', label: t('files.shortcut_copy'), keys: [modKeyBadge, 'C'] },
  { id: 'cut', label: t('files.shortcut_cut'), keys: [modKeyBadge, 'X'] },
  { id: 'paste', label: t('files.shortcut_paste'), keys: [modKeyBadge, 'V'] },
  { id: 'ren', label: t('files.shortcut_rename'), keys: ['F2'] },
  { id: 'del', label: t('files.shortcut_delete'), keys: ['Del'] },
  { id: 'hid', label: t('files.shortcut_hidden'), keys: [modKeyBadge, 'H'] },
])

// Reconstructs each breadcrumb by slicing cwd itself rather than assuming
// a Unix-style leading "/" -- production paths are always "/home/..."
// (the only shape a real Sambly deployment ever produces), but building it
// this way costs nothing and stays correct if this ever runs against a
// differently-rooted path (e.g. a Windows-style dev/test root).
const crumbs = computed(() => {
  if (cwd.value === '/') return [{ key: 'root', label: '/', isLast: true, go: () => {} }]
  const full = cwd.value
  const isUnix = full.startsWith('/')
  const parts = full.split('/').filter(Boolean)
  const list = [{ key: 'root', label: '/', isLast: false, go: () => load('/') }]
  parts.forEach((p, i) => {
    // A fresh `const` per call -- not a shared outer variable every
    // closure would otherwise end up reading the final value of.
    const segment = parts.slice(0, i + 1).join('/')
    const path = isUnix ? '/' + segment : segment
    list.push({ key: path, label: p, isLast: i === parts.length - 1, go: () => load(path) })
  })
  return list
})

const hiddenCount = computed(() => entries.value.filter((e) => e.name.startsWith('.')).length)
const filteredEntries = computed(() => {
  const q = query.value.trim().toLowerCase()
  const base = showHidden.value ? entries.value : entries.value.filter((e) => !e.name.startsWith('.'))
  const list = q ? base.filter((e) => e.name.toLowerCase().includes(q)) : base.slice()
  list.sort((a, b) => {
    if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1
    const byName = a.name.localeCompare(b.name)
    let d = byName
    if (sortBy.value === 'size') d = (a.size || 0) - (b.size || 0) || byName
    if (sortBy.value === 'modified') d = a.modified_at.localeCompare(b.modified_at) || byName
    return sortDesc.value ? -d : d
  })
  return list
})
const isEmpty = computed(() => filteredEntries.value.length === 0)
// The "total" here is the hidden-filter's own base, not the raw entry
// count -- a dot-file suppressed by the ⌘H toggle shouldn't count
// towards "N of M" any more than it counts towards "M" on its own.
const visibleTotal = computed(() => (showHidden.value ? entries.value.length : entries.value.length - hiddenCount.value))
const countLabel = computed(() => {
  const q = query.value.trim()
  return q
    ? t('files.count_label_filtered', { count: filteredEntries.value.length, total: visibleTotal.value })
    : t('files.count_label', { count: visibleTotal.value })
})
const clipLabel = computed(() =>
  clip.value ? t(clip.value.op === 'cut' ? 'files.clipboard_cut' : 'files.clipboard_copy', { count: clip.value.items.length }) : ''
)
const existingShareNames = computed(() => shares.value.map((s) => s.name.toLowerCase()))
// Only what is on screen: an action must never reach a file the filter or
// the hidden-files switch currently hides.
const selectedEntries = computed(() => filteredEntries.value.filter((e) => sel.value.includes(e.path)))
watch(filteredEntries, (list) => {
  const kept = sel.value.filter((p) => list.some((e) => e.path === p))
  if (kept.length !== sel.value.length) sel.value = kept
})

function sortArrow(key) {
  if (sortBy.value !== key) return ''
  return sortDesc.value ? '↓' : '↑'
}
// Names start A to Z, sizes and dates with the largest/newest.
function setSort(key) {
  if (sortBy.value === key) sortDesc.value = !sortDesc.value
  else {
    sortBy.value = key
    sortDesc.value = key !== 'name'
  }
}
function isSelected(e) {
  return sel.value.includes(e.path)
}
function toggleSelect(e) {
  sel.value = isSelected(e) ? sel.value.filter((p) => p !== e.path) : sel.value.concat(e.path)
}
function onRowClick(e, evt) {
  const paths = filteredEntries.value.map((x) => x.path)
  if (evt.shiftKey && selectAnchor && paths.includes(selectAnchor)) {
    const a = paths.indexOf(selectAnchor)
    const b = paths.indexOf(e.path)
    sel.value = paths.slice(Math.min(a, b), Math.max(a, b) + 1)
    return
  }
  if (evt.metaKey || evt.ctrlKey) {
    selectAnchor = e.path
    toggleSelect(e)
    return
  }
  selectAnchor = e.path
  sel.value = [e.path]
}

// The open folder is part of the address (?path=...), so a reload stays
// there and Back goes to the previous folder. The address follows a folder
// that could actually be opened, never the other way round -- except when
// it changes by itself (Back/Forward), see the watcher below.
const state = ref('loading')
let loadSeq = 0
let mounted = true
const pathInUrl = () => (typeof route.query.path === 'string' && route.query.path) || '/'
async function load(path, replaceUrl) {
  const seq = ++loadSeq
  try {
    const res = await api.get(`/api/v1/files?path=${encodeURIComponent(path)}`)
    if (!mounted || seq !== loadSeq) return // left the screen, or a later click won
    if (res.path !== cwd.value) query.value = ''
    cwd.value = res.path
    parentPath.value = res.parent
    isList.value = res.is_list
    entries.value = res.entries
    state.value = 'ready'
    shareNameHere.value = res.share_name || ''
    sel.value = []
    if (pathInUrl() !== res.path) await router[replaceUrl ? 'replace' : 'push']({ name: 'files', query: res.path === '/' ? {} : { path: res.path } })
  } catch (err) {
    if (!mounted || seq !== loadSeq) return
    if (state.value !== 'ready') state.value = 'failed'
    toast(t('common.error_title'), err.message, 'err')
    // The address names a folder that can't be opened (deleted, or no
    // longer allowed): start from the top rather than show nothing.
    if (path !== '/' && path === pathInUrl()) load(cwd.value === path ? '/' : cwd.value, true)
  }
}
watch(() => route.query.path, () => {
  if (route.name === 'files' && pathInUrl() !== cwd.value) load(pathInUrl())
})
async function loadShareData() {
  try {
    const [u, g, sh] = await Promise.all([
      api.get('/api/v1/samba/users'),
      api.get('/api/v1/samba/groups'),
      api.get('/api/v1/samba/shares'),
    ])
    usersForWizard.value = u.users || []
    groupsForWizard.value = (g.groups || []).map((x) => ({ ...x, members: x.members || [] }))
    shares.value = sh.shares || []
  } catch (e) {
    // ShareWizard just runs with empty suggestion lists if this fails.
  }
}
function closeUpMenu() {
  upMenuOpen.value = false
}
// A centered modal now (was a popover anchored to the button -- that
// approach kept getting clipped by .fb-card's own overflow:hidden). Also closes the upload menu when opening.
function toggleKeys(evt) {
  evt.stopPropagation()
  keysOpen.value = !keysOpen.value
  upMenuOpen.value = false
}
// Escape empties the filter first and leaves it second.
function leaveFilter() {
  if (query.value) query.value = ''
  else filterEl.value?.blur()
}
function onGlobalKeydown(evt) {
  // An open dialog owns the keyboard (modal.js): nothing here may act on
  // files behind it.
  if (anyModalOpen()) return
  // Before the text-field check: it must work from another field too.
  if ((evt.metaKey || evt.ctrlKey) && !evt.shiftKey && !evt.altKey && evt.key.toLowerCase() === 'f') {
    evt.preventDefault()
    filterEl.value?.focus()
    filterEl.value?.select()
    return
  }
  const t = evt.target
  if (t && (/^(input|textarea|select)$/i.test(t.tagName) || t.isContentEditable)) return
  const mod = evt.metaKey || evt.ctrlKey
  const paths = filteredEntries.value.map((x) => x.path)

  if (mod && evt.key.toLowerCase() === 'a') {
    evt.preventDefault()
    sel.value = paths.slice()
    return
  }
  if (mod && evt.key.toLowerCase() === 'h') {
    evt.preventDefault()
    toggleShowHidden()
    return
  }
  if (mod && evt.key.toLowerCase() === 'c') {
    if (!sel.value.length) return
    evt.preventDefault()
    copyItems(selectedEntries.value)
    return
  }
  if (mod && evt.key.toLowerCase() === 'x') {
    if (!sel.value.length) return
    evt.preventDefault()
    cutItems(selectedEntries.value)
    return
  }
  if (mod && evt.key.toLowerCase() === 'v') {
    if (!clip.value) return
    evt.preventDefault()
    pasteHere()
    return
  }
  if (evt.key === 'Delete' || (evt.key === 'Backspace' && mod)) {
    if (!sel.value.length) return
    evt.preventDefault()
    confirmDelete(selectedEntries.value)
    return
  }
  if (evt.key === 'Enter') {
    const it = selectedEntries.value[0]
    // On a focused button or link Enter belongs to that.
    if (!it || evt.target.closest?.('button, a, select, summary')) return
    evt.preventDefault()
    onRowDbl(it)
    return
  }
  if (evt.key === 'F2') {
    const it = selectedEntries.value[0]
    if (!it) return
    evt.preventDefault()
    startRename(it)
    return
  }
  if (evt.key === 'Escape') {
    upMenuOpen.value = false
    if (sel.value.length) {
      evt.preventDefault()
      sel.value = []
    }
    return
  }
  if (evt.key === 'ArrowDown' || evt.key === 'ArrowUp') {
    if (!paths.length) return
    evt.preventDefault()
    const cur = sel.value.length ? paths.indexOf(sel.value[sel.value.length - 1]) : -1
    const next = evt.key === 'ArrowDown' ? Math.min(paths.length - 1, cur + 1) : Math.max(0, cur < 0 ? 0 : cur - 1)
    const path = paths[next]
    if (evt.shiftKey && selectAnchor && paths.includes(selectAnchor)) {
      const a = paths.indexOf(selectAnchor)
      sel.value = paths.slice(Math.min(a, next), Math.max(a, next) + 1)
    } else {
      selectAnchor = path
      sel.value = [path]
    }
    nextTick(() => document.querySelector(`[data-row="${next}"]`)?.scrollIntoView({ block: 'nearest' }))
  }
}
onMounted(() => {
  // "Browse" on the Shares screen links here with ?path=<share's real
  // backing path> so it lands directly in that share's folder instead
  // of the root listing. Falls back to '/' for a plain /files visit, or
  // if the path Samba has on file for that share now falls outside
  // allowed_dirs -- load() already shows a toast on that failure.
  load(pathInUrl())
  refreshSambaStatus().catch(() => {})
  loadShareData()
  document.addEventListener('keydown', onGlobalKeydown)
  document.addEventListener('click', closeUpMenu)
})
onUnmounted(() => {
  mounted = false
  document.removeEventListener('keydown', onGlobalKeydown)
  document.removeEventListener('click', closeUpMenu)
})

function goUp() {
  if (parentPath.value === null) {
    toast(t('files.boundary_reached_title'), t('files.boundary_reached_body', { dir: cwd.value }), 'info')
    return
  }
  load(parentPath.value)
}
function onRowDbl(e) {
  if (e.is_link) {
    toast(t('common.error_title'), t('errors.symlink_not_allowed'), 'err')
    return
  }
  if (e.is_dir) load(e.path)
  else editItem(e)
}

// ---- text editor ----
// Whether a file can be opened here is decided purely by content (a NUL
// byte in the first few KB, the same heuristic git uses) -- never by
// extension. A ".ts" TypeScript source and a ".ts" video container share
// an extension but only one is text, so the server (files.ReadText)
// makes this call, not a client-side list.
const editorItem = ref(null)
async function editItem(e) {
  try {
    const res = await api.get('/api/v1/files/read?path=' + encodeURIComponent(e.path))
    editorItem.value = { path: e.path, name: e.name, content: res.content, size: res.size, mode: res.mode, writable: res.writable, encoding: res.encoding, hash: res.hash }
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
}
function closeEditor() {
  editorItem.value = null
}
function onEditorSaved() {
  load(cwd.value)
}

// ---- new folder ----
function openNewFolder() {
  if (isList.value) return
  newFolderName.value = ''
  newFolderOpen.value = true
}
const submitNewFolder = once(async () => {
  const name = newFolderName.value.trim()
  if (!name) return
  try {
    await api.post('/api/v1/files/mkdir', { dir: cwd.value, name })
    newFolderOpen.value = false
    toast(t('files.mkdir_toast'), name, 'ok')
    load(cwd.value)
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
})

// ---- new file ----
// Creates an empty file with a placeholder name, then drops straight
// into the same inline-rename input "New folder" already left as
// dead space for -- mirrors how desktop file managers create a new
// file so the user can type any real name over it immediately
// (index.php, index.html, .htaccess, .noname, ...) rather than being
// funneled through a name-first modal that would have to guess at
// validation rules for names with no extension or a leading dot.
const newFile = once(async () => {
  if (isList.value) return
  const base = t('files.new_file_default_name')
  let name = base
  let attempt = 1
  while (true) {
    try {
      const res = await api.post('/api/v1/files/touch', { dir: cwd.value, name })
      await load(cwd.value)
      const created = entries.value.find((e) => e.path === res.path)
      if (created) startRename(created)
      return
    } catch (err) {
      if (err.code !== 'path_exists' || attempt >= 50) {
        toast(t('common.error_title'), err.message, 'err')
        return
      }
      attempt += 1
      name = `${base} (${attempt})`
    }
  }
})

// ---- permissions ----
// Ported from the design's own bitsOf()/explain() pair so
// the hint text under the mode field reads the same way the share
// wizard's own permission matrix explains a mode.
function bitsOfMode(mode) {
  const c = String(mode).slice(-3).padStart(3, '0').split('').map(Number)
  return { or: !!(c[0] & 4), ow: !!(c[0] & 2), ox: !!(c[0] & 1), gr: !!(c[1] & 4), gw: !!(c[1] & 2), gx: !!(c[1] & 1), tr: !!(c[2] & 4), tw: !!(c[2] & 2), tx: !!(c[2] & 1) }
}
function explainMode(mode) {
  const b = bitsOfMode(mode)
  const part = (r, w, x) => (!r && !w && !x)
    ? t('files.perm_access_none')
    : [r && t('files.perm_access_read'), w && t('files.perm_access_write'), x && t('files.perm_access_enter')].filter(Boolean).join(' + ')
  return t('files.perm_explain', { owner: part(b.or, b.ow, b.ox), group: part(b.gr, b.gw, b.gx), other: part(b.tr, b.tw, b.tx) })
}
const permHint = computed(() => (permMode.value ? explainMode(permMode.value) : ''))
// Mirrors ShareWizard.vue's onModeInput -- writes event.target.value
// directly rather than through a v-model-backed computed setter, so a
// fast keystroke can't slip past Vue's DOM-sync skip-while-focused
// optimization (found in use: typing invalid characters quickly could
// leave them stuck on screen even though the sanitized value was still
// what got sent to the server).
function onPermModeInput(e) {
  const clean = e.target.value.replace(/[^0-7]/g, '').slice(-3)
  e.target.value = clean
  permMode.value = clean
}
const permSub = computed(() => {
  if (!permItems.value) return ''
  const label = permItems.value.length === 1 ? permItems.value[0].name : t('files.sel_count', { count: permItems.value.length })
  return label + ' · ' + cwd.value
})
function openPermissions(items) {
  if (!items.length) return
  permItems.value = items
  permMode.value = (items[0].mode || '0755').slice(-3)
  permOwner.value = items[0].owner || ''
}
function openPermissionsFromProps() {
  const item = propsItem.value
  propsItem.value = null
  if (item) openPermissions([item])
}
function closePermissions() {
  permItems.value = null
}
const submitPermissions = once(async () => {
  if (!permItems.value || !permMode.value) return
  const items = permItems.value
  const mode = permMode.value
  const owner = permOwner.value.trim()
  try {
    const res = await api.post('/api/v1/files/permissions', { paths: items.map((i) => i.path), mode, owner })
    const label = items.length === 1 ? items[0].name : t('files.sel_count', { count: items.length })
    if (res.failed && res.failed.length) {
      // Left open on any failure, same as the New Folder modal on a
      // rejected name -- a bad mode/owner is something the admin can fix
      // in this same field and retry, unlike a batch delete's per-path
      // filesystem-state failures. The reason comes from the first
      // failure's own error code (mode/owner apply uniformly across a
      // selection, so in practice every failure shares the same code) --
      // never the generic upload-style "X uploaded, Y failed" copy, which
      // says nothing about *why* (e.g. a refused world-writable mode).
      const reason = t('errors.' + res.failed[0].code)
      const body = res.updated.length ? t('files.perm_partial_toast', { ok: res.updated.length, failed: res.failed.length, reason }) : reason
      toast(t('common.error_title'), body, 'err')
    } else {
      toast(t('files.perm_applied_toast'), label + ' → ' + mode, 'ok')
      permItems.value = null
    }
    load(cwd.value)
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
})

// ---- inline rename ----
function startRename(e) {
  renamingPath.value = e.path
  renameValue.value = e.name
  nextTick(() => {
    const el = document.getElementById('fb-rename-input')
    if (el) {
      el.focus()
      el.select()
    }
  })
}
function cancelRename() {
  renamingPath.value = null
}
async function submitRename(e) {
  // Enter both submits directly and, since the input is about to be
  // removed from the DOM, triggers the input's own blur -- which also
  // calls this function. Bail if we're not still "in" this rename (the
  // first call already cleared it) so the request is never sent twice.
  if (renamingPath.value !== e.path) return
  const newName = renameValue.value.trim()
  renamingPath.value = null
  if (!newName || newName === e.name) return
  try {
    await api.post('/api/v1/files/rename', { path: e.path, name: newName })
    toast(t('files.renamed_toast'), e.name + ' → ' + newName, 'ok')
    load(cwd.value)
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
}

// ---- copy / cut / paste / delete ----
// Both take an items array so a context-menu click on a multi-selection
// carries the whole selection, not just the row that was clicked --
// mirroring the pattern confirmDelete/compressItems/openPermissions
// already use below in buildItemMenu.
function copyItems(items) {
  clip.value = { op: 'copy', items: items.map((e) => ({ name: e.name, path: e.path })) }
}
function cutItems(items) {
  clip.value = { op: 'cut', items: items.map((e) => ({ name: e.name, path: e.path })) }
}
// The n-th auto-suffixed variant of a name -- "(copy)", then "(copy 2)",
// "(copy 3)", ... -- shared by every collision-retry loop below so they
// can't drift into two different naming conventions for the same idea.
function suffixedName(name, n) {
  const dot = name.lastIndexOf('.')
  const stem = dot > 0 ? name.slice(0, dot) : name
  const ext = dot > 0 ? name.slice(dot) : ''
  const word = t('files.copy_suffix')
  return `${stem} (${n === 1 ? word : word + ' ' + n})${ext}`
}
// Pasting a copy where the plain name collides (most commonly: pasting
// back into the item's own folder, where the plain name is always taken
// by the source itself) auto-suffixes "(copy)", "(copy 2)", ... instead
// of surfacing a conflict error -- the universal desktop-file-manager
// behavior for Paste, and the same collision-avoidance loop newFile()
// already uses for "New file (2)".
async function copyWithAutoName(item, dstDir) {
  try {
    return await api.post('/api/v1/files/copy', { src: item.path, dst_dir: dstDir })
  } catch (err) {
    if (err.code !== 'path_exists') throw err
  }
  for (let n = 1; n <= 50; n++) {
    try {
      return await api.post('/api/v1/files/copy', { src: item.path, dst_dir: dstDir, name: suffixedName(item.name, n) })
    } catch (err) {
      if (err.code !== 'path_exists') throw err
    }
  }
  throw new Error(t('files.too_many_copies'))
}
async function pasteHere() {
  if (!clip.value || isList.value) return
  const isCut = clip.value.op === 'cut'
  const dir = cwd.value
  let ok = 0
  let failed = 0
  let reason = ''
  for (const item of clip.value.items) {
    try {
      if (isCut) await api.post('/api/v1/files/move', { src: item.path, dst_dir: dir })
      else await copyWithAutoName(item, dir)
      ok++
    } catch (err) {
      failed++
      reason = reason || err.message
    }
  }
  if (isCut) clip.value = null
  if (failed) toast(t('common.error_title'), ok ? t('files.paste_partial_toast', { ok, failed }) + ' ' + reason : reason, 'err')
  else toast(t('files.pasted_toast'), '', 'ok')
  load(cwd.value)
}
function confirmDelete(items) {
  const title = items.length === 1 ? safeName(items[0].name) : t('files.sel_count', { count: items.length })
  const body = items.length === 1 ? t('files.delete_confirm_body') : t('files.delete_confirm_body_multi', { count: items.length })
  const shared = items.filter((i) => i.share_name).map((i) => i.share_name)
  confirmShow({
    title: t('files.ctx_delete') + ': ' + title + '?',
    body,
    impact: shared.length ? t('files.delete_confirm_shared', { shares: shared.join(', ') }) : '',
    actionLabel: t('files.ctx_delete'),
    color: 'var(--err)', soft: 'var(--err-soft)', icon: 'trash-2',
    dangerous: true,
    onConfirm: async () => {
      try {
        const res = await api.post('/api/v1/files/delete', { paths: items.map((i) => i.path) })
        const ok = (res.deleted || []).length
        const failed = res.failed || []
        if (failed.length) {
          const reason = t('errors.' + failed[0].code)
          toast(t('common.error_title'), ok ? t('files.delete_partial_toast', { ok, failed: failed.length, reason }) : reason, 'err')
        } else toast(t('files.deleted_toast'), items.length === 1 ? items[0].name : t('files.count_label', { count: ok }), 'warn')
        load(cwd.value)
      } catch (err) {
        toast(t('common.error_title'), err.message, 'err')
      }
    },
  })
}

// ---- compress / extract (.zip only -- picked over tar.gz as the least
// hassle for both users, since Windows Explorer opens it natively with no
// extra software, and Go's stdlib handles reading and writing it equally
// easily) ----
function isZipFile(e) {
  return !e.is_dir && extOf(e.name) === 'zip'
}
// Compress/Extract are synchronous, potentially long-running requests
// (verified live against production: neither is tied to the client
// connection, so navigating away mid-operation neither corrupts nor
// interrupts it -- only the current page's own feedback would vanish).
// With no interim byte-accurate progress available from the backend
// short of a bigger job-queue rework, an indeterminate bar -- same visual
// language as the real upload progress bar -- is the honest minimum-cost
// signal that something is still running.
async function compressItems(items) {
  const name = items.length === 1
    ? items[0].name + '.zip'
    : t('files.archive_default_name') + '.zip'
  const opId = ++archiveOpSeq
  archiveOps.value.push({ id: opId, name, kind: 'compress' })
  try {
    await api.post('/api/v1/files/compress', { paths: items.map((i) => i.path), dir: cwd.value, name })
    toast(t('files.compressed_toast'), name, 'ok')
    load(cwd.value)
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  } finally {
    archiveOps.value = archiveOps.value.filter((o) => o.id !== opId)
  }
}
// A top-level entry colliding with something already in the destination
// (most commonly: extracting an archive back where the thing it was
// compressed from still exists) used to be a dead-end error. The backend
// now reports exactly which top-level names collided instead of failing
// outright; this retries with an auto-suffixed "(copy)"/"(copy 2)" name
// for each one, the same collision-avoidance idea copyWithAutoName above
// already applies to Paste -- extracting should offer the same way out.
async function extractWithAutoRename(path) {
  const attempt = {} // original top-level name -> how many suffixes tried so far
  let renames
  for (let round = 0; round <= 50; round++) {
    try {
      return await api.post('/api/v1/files/extract', { path, renames })
    } catch (err) {
      if (err.code !== 'archive_top_level_exists' || !Array.isArray(err.data?.conflicts)) throw err
      renames = { ...renames }
      for (const name of err.data.conflicts) {
        attempt[name] = (attempt[name] || 0) + 1
        renames[name] = suffixedName(name, attempt[name])
      }
    }
  }
  throw new Error(t('files.too_many_copies'))
}
async function extractItem(e) {
  const opId = ++archiveOpSeq
  archiveOps.value.push({ id: opId, name: e.name, kind: 'extract' })
  try {
    await extractWithAutoRename(e.path)
    toast(t('files.extracted_toast'), e.name, 'ok')
    load(cwd.value)
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  } finally {
    archiveOps.value = archiveOps.value.filter((o) => o.id !== opId)
  }
}

// Looks up the full share object (name, enabled, ...) an entry's
// share_name points to, from the same `shares` list already fetched
// for the wizard's suggestion lists -- the file listing API only ever
// sends back the bare name, never the share's own enabled state.
function shareFor(e) {
  return e.share_name ? shares.value.find((s) => s.name === e.share_name) || null : null
}
// Green while the share is enabled, amber once it's been stopped --
// null (share list not loaded yet, or share_name pointing at something
// shareFor can't find) falls back to the enabled look rather than
// flashing amber for a beat on every page load.
function shareBadgeStyle(e) {
  const sh = shareFor(e)
  const active = !sh || sh.enabled
  return { background: active ? 'var(--ok-soft)' : 'var(--warn-soft)', color: active ? 'var(--ok-text)' : 'var(--warn-text)' }
}
function shareBadgeTitle(e) {
  const sh = shareFor(e)
  const base = t('files.footer_shared', { name: e.share_name })
  return sh && !sh.enabled ? base + ' — ' + t('shares.badge_disabled') : base
}

// ---- share quick action ----
// Only ever called for an entry with no share_name (buildItemMenu routes
// an already-shared folder to toggleShareForEntry instead), so this is
// always the "create a new share" path.
function shareItem(e) {
  wizardEditShare.value = null
  // Samba can only ever share a directory (a share's root must be a
  // folder for smbd to serve it -- docs/SECURITY.md: "The share root
  // directory") -- "Share this file" prefilling the file's own path
  // sent the wizard straight into wizard_path_hint_conflict_file with
  // no way to recover. It really means "share the folder this file
  // lives in", which is cwd itself here (e is always a child of the
  // folder currently being browsed).
  if (e.is_dir) {
    wizardInitialPath.value = e.path
  } else {
    wizardInitialPath.value = cwd.value
    toast(t('files.share_file_uses_folder_toast'), cwd.value, 'info')
  }
  wizardOpen.value = true
}
// A folder that's already a share's root gets a stop/start-sharing
// toggle in its context menu instead of "Share this folder" -- clicking
// "Share" on it again used to silently reroute into the edit wizard
// (confusing: the label never said "already shared"). This mirrors the
// same enable/disable endpoint the Shares screen's own toggle uses.
async function toggleShareForEntry(share) {
  const next = !share.enabled
  try {
    const res = await api.post(`/api/v1/samba/shares/${encodeURIComponent(share.name)}/${next ? 'enable' : 'disable'}`)
    const i = shares.value.findIndex((s) => s.name === share.name)
    if (i >= 0) shares.value[i] = res
    toast(next ? t('shares.enabled_toast') : t('shares.disabled_toast'), share.name, next ? 'ok' : 'warn')
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
}
function onWizardSaved(saved) {
  const wasEdit = !!wizardEditShare.value
  const i = shares.value.findIndex((s) => s.name.toLowerCase() === saved.name.toLowerCase())
  if (i >= 0) shares.value[i] = saved
  else shares.value.push(saved)
  wizardOpen.value = false
  wizardEditShare.value = null
  toast(wasEdit ? t('shares.updated_toast') : t('shares.created_toast'), saved.name, 'ok')
  load(cwd.value)
}

// ---- download ----
function downloadItem(e) {
  toast(t('files.download_started_toast'), e.name, 'info')
  // A link, not a change of page: that would ask about a running upload.
  const a = document.createElement('a')
  a.href = `/api/v1/files/download?path=${encodeURIComponent(e.path)}`
  a.download = ''
  a.click()
}

// ---- upload ----
function toggleUpMenu(evt) {
  evt.stopPropagation()
  upMenuOpen.value = !upMenuOpen.value
}
function triggerUpload() {
  upMenuOpen.value = false
  fileInputEl.value?.click()
}
function triggerFolderUpload() {
  upMenuOpen.value = false
  folderInputEl.value?.click()
}
// Files dropped as part of a folder: the browser gives them no relative
// path of their own (see collectDropped).
const droppedPaths = new WeakMap()
function relPath(f) {
  return droppedPaths.get(f) || f.webkitRelativePath || f.name
}
// One request has a size limit on the server and can't be resumed, so a big
// selection goes up in parts. A part that fails as a whole (too large, disk
// full) counts for its own files only.
const BATCH_FILES = 200
const BATCH_BYTES = 256 * 1024 * 1024
async function sendUpload(files, dir, overwrite, onProgress, signal) {
  const batches = []
  let size = 0
  for (const f of files) {
    const last = batches[batches.length - 1]
    if (!last || last.length >= BATCH_FILES || size + f.size > BATCH_BYTES) {
      batches.push([f])
      size = f.size
    } else {
      last.push(f)
      size += f.size
    }
  }
  const weigh = (list) => list.reduce((n, f) => n + f.size + 1, 0)
  const total = weigh(files)
  const out = { uploaded: [], failed: [] }
  let sent = 0
  for (const batch of batches) {
    const weight = weigh(batch)
    try {
      const res = await sendBatch(batch, dir, overwrite, (pct) => onProgress((sent + weight * pct / 100) / total * 100), signal)
      out.uploaded.push(...(res.uploaded || []))
      out.failed.push(...(res.failed || []))
    } catch (err) {
      if (batches.length === 1 || !err.code || err.code === 'aborted' || err.code === 'unauthorized') throw err
      out.failed.push(...batch.map((f) => ({ name: relPath(f), code: err.code })))
    }
    sent += weight
  }
  return out
}
async function sendBatch(files, dir, overwrite, onProgress, signal) {
  const form = new FormData()
  files.forEach((f) => {
    // A multipart file part's own filename can never carry directory
    // components (RFC 7578; Go's mime/multipart enforces this via
    // filepath.Base), so a folder upload's relative path travels here
    // instead, ahead of its file: the server writes as it reads.
    form.append('paths', relPath(f))
    form.append('files', f, relPath(f))
  })
  const url = `/api/v1/files/upload?dir=${encodeURIComponent(dir)}${overwrite ? '&overwrite=1' : ''}`
  return api.upload(url, form, onProgress || (() => {}), signal)
}
async function uploadFiles(fileList) {
  const files = Array.from(fileList || [])
  // Fixed now: the user may open another folder while this runs.
  const dir = cwd.value
  if (!files.length || isList.value) return
  const abort = new AbortController()
  const items = files.map((f) => ({ id: Math.random().toString(36).slice(2), name: relPath(f), dir, abort, pct: 0, state: 'uploading' }))
  const ids = items.map((it) => it.id)
  uploads.value.push(...items)
  // Mutate through uploads.value, not the raw items array: reactive()
  // lazily wraps each pushed object in its own proxy on first access, a
  // different reference from the raw object in `items` (cached per
  // target via a WeakMap, so it's stable, just not ===-equal to items[i]).
  // Mutating raw `items` objects directly never goes through that proxy's
  // set trap, so Vue never sees the change -- the progress bar's fill
  // silently stopped updating past its first render. Filtering by id
  // below avoids the same trap for removal.
  const uploadsById = () => uploads.value.filter((u) => ids.includes(u.id))
  const onProgress = (pct) => { uploadsById().forEach((it) => { it.pct = pct }) }
  let ok = 0
  let failedCount = 0
  let skipped = 0
  let reason = ''
  let hardError = false
  try {
    const res = await sendUpload(files, dir, false, onProgress, abort.signal)
    ok = (res.uploaded || []).length
    let failed = res.failed || []
    const conflicts = failed.filter((f) => f.code === 'path_exists')
    const other = failed.filter((f) => f.code !== 'path_exists')

    if (conflicts.length) {
      const names = conflicts.map((c) => c.name)
      const proceed = await new Promise((resolve) => {
        confirmShow({
          title: t('files.overwrite_confirm_title'),
          body: names.slice(0, 10).join(', ') + (names.length > 10 ? ' …' : ''),
          detail: dir,
          actionLabel: t('files.overwrite_confirm_action'),
          color: 'var(--warn)', soft: 'var(--warn-soft)',
          onConfirm: () => resolve(true),
          onCancel: () => resolve(false),
        })
      })
      if (proceed) {
        const retryFiles = files.filter((f) => names.includes(relPath(f)))
        const retryRes = await sendUpload(retryFiles, dir, true, onProgress, abort.signal)
        ok += (retryRes.uploaded || []).length
        other.push(...(retryRes.failed || []))
      } else {
        skipped = conflicts.length // the user's own choice, not an error
        uploadsById().forEach((it) => { if (names.includes(it.name)) it.state = 'skipped' })
      }
    }

    failedCount = other.length
    if (failedCount) reason = t('errors.' + other[0].code)
    uploadsById().forEach((it) => { it.pct = 100; if (it.state !== 'skipped') it.state = other.some((f) => f.name === it.name) ? 'error' : 'done' })
  } catch (err) {
    hardError = true
    uploadsById().forEach((it) => { it.state = 'error' })
    if (err.code === 'aborted') toast(t('files.upload_cancelled_toast'), '', 'info')
    else toast(t('common.error_title'), err.message, 'err')
  } finally {
    if (mounted && cwd.value === dir) load(dir)
    // Status bars stay up at 100% for a beat so a fast upload doesn't just
    // flash and vanish, then all clear together and a single toast takes
    // over -- rather than the toast firing immediately while the bars are
    // still visible for several more seconds, which read as two separate,
    // out-of-sync completion signals.
    setTimeout(() => {
      uploads.value = uploads.value.filter((u) => !ids.includes(u.id))
      if (hardError) return
      if (failedCount) toast(t('common.error_title'), (ok ? t('files.upload_partial_toast', { ok, failed: failedCount }) + ' ' : '') + reason, 'err')
      else if (skipped) toast(t('files.upload_skipped_toast'), t('files.upload_skipped_count', { ok, skipped }), 'info')
      else toast(t('files.upload_done_toast'), t('files.upload_done_count', { count: ok }), 'ok')
    }, 5000)
  }
}
function onFileInputChange(evt) {
  uploadFiles(evt.target.files)
  evt.target.value = ''
}
function onFolderInputChange(evt) {
  uploadFiles(evt.target.files)
  evt.target.value = ''
}
// A dropped folder arrives as a single entry that has to be walked; its
// place in dataTransfer.files is an unreadable stand-in.
async function collectDropped(dataTransfer) {
  // Must be read before the first await: the browser empties the list then.
  const roots = Array.from(dataTransfer.items || []).map((i) => i.webkitGetAsEntry && i.webkitGetAsEntry()).filter(Boolean)
  const plain = Array.from(dataTransfer.files)
  if (!roots.some((r) => r.isDirectory)) return plain
  const out = []
  const walk = async (entry, prefix) => {
    if (entry.isFile) {
      const f = await new Promise((resolve, reject) => entry.file(resolve, reject))
      droppedPaths.set(f, prefix + f.name)
      out.push(f)
      return
    }
    const reader = entry.createReader()
    for (;;) { // hands out at most 100 at a time
      const batch = await new Promise((resolve, reject) => reader.readEntries(resolve, reject))
      if (!batch.length) break
      for (const child of batch) await walk(child, prefix + entry.name + '/')
    }
  }
  for (const r of roots) await walk(r, '')
  return out
}
async function onDrop(evt) {
  dragOver.value = false
  if (isList.value) return
  try {
    uploadFiles(await collectDropped(evt.dataTransfer))
  } catch (e) {
    toast(t('common.error_title'), t('files.drop_unreadable'), 'err')
  }
}
const uploadsActive = computed(() => uploads.value.some((u) => u.state === 'uploading'))
// Closing the tab would cut the upload off.
const holdTab = (e) => { if (uploadsActive.value) e.preventDefault() }
window.addEventListener('beforeunload', holdTab)
onBeforeUnmount(() => window.removeEventListener('beforeunload', holdTab))
function cancelUploads() {
  new Set(uploads.value.filter((u) => u.state === 'uploading').map((u) => u.abort)).forEach((a) => a.abort())
}
function uploadColor(u) {
  if (u.state === 'skipped') return 'var(--text3)'
  return u.state === 'error' ? 'var(--err)' : u.pct >= 100 ? 'var(--ok)' : 'var(--brand)'
}
function uploadLabel(u) {
  if (u.state === 'skipped') return t('files.upload_state_skipped')
  return u.state === 'error' ? t('files.upload_state_denied') : u.pct >= 100 ? t('files.upload_state_complete') : u.pct + '%'
}

// ---- context menus ----
function showCtxAt(x, y, title, items) {
  showCtx({ x, y, title, items })
}
function buildItemMenu(e) {
  const mk = (label, run, opts) => ({ label, run: () => { hideCtx(); run() }, key: opts && opts.key, danger: opts && opts.danger })
  const sep = { sep: true }
  const list = []
  list.push(mk(t('files.ctx_open'), () => onRowDbl(e), { key: '⏎' }))
  if (!e.is_dir && !e.is_link) {
    list.push(mk(t('files.ctx_edit'), () => editItem(e)))
    list.push(mk(t('files.ctx_download'), () => downloadItem(e)))
  }
  const linkedShare = shareFor(e)
  if (linkedShare) {
    list.push(mk(linkedShare.enabled ? t('files.ctx_share_stop') : t('files.ctx_share_start'), () => toggleShareForEntry(linkedShare)))
  } else {
    list.push(mk(e.is_dir ? t('files.ctx_share_folder') : t('files.ctx_share_file'), () => shareItem(e)))
  }
  list.push(sep)
  list.push(mk(t('files.ctx_rename'), () => startRename(e), { key: 'F2' }))
  list.push(mk(t('files.ctx_copy'), () => copyItems(isSelected(e) ? selectedEntries.value : [e])))
  list.push(mk(t('files.ctx_cut'), () => cutItems(isSelected(e) ? selectedEntries.value : [e])))
  list.push(isZipFile(e)
    ? mk(t('files.ctx_extract'), () => extractItem(e))
    : mk(t('files.ctx_compress'), () => compressItems(isSelected(e) ? selectedEntries.value : [e])))
  list.push(sep)
  list.push(mk(t('files.ctx_properties'), () => (propsItem.value = e)))
  list.push(mk(t('files.ctx_permissions'), () => openPermissions(isSelected(e) ? selectedEntries.value : [e])))
  list.push(sep)
  list.push(mk(t('files.ctx_delete'), () => confirmDelete(isSelected(e) ? selectedEntries.value : [e]), { key: 'Del', danger: true }))
  return list
}
function openRowContextMenu(evt, e) {
  evt.preventDefault()
  evt.stopPropagation()
  if (!isSelected(e)) sel.value = [e.path]
  showCtxAt(evt.clientX, evt.clientY, safeName(e.name), buildItemMenu(e))
}
function openRowMenuButton(evt, e) {
  evt.preventDefault()
  if (!isSelected(e)) sel.value = [e.path]
  const rect = evt.currentTarget.getBoundingClientRect()
  showCtxAt(rect.left - 210, rect.bottom + 4, safeName(e.name), buildItemMenu(e))
}
// Bound on the table/grid container so right-clicking anywhere that isn't
// a row (blank space below/around the rows) still offers New folder /
// Upload / Paste -- rows themselves stop propagation in
// openRowContextMenu, so this never double-fires over an item's own menu.
function openBackgroundMenu(evt) {
  evt.preventDefault()
  const mk = (label, run) => ({ label, run: () => { hideCtx(); run() } })
  const items = [mk(t('files.ctx_new_folder'), openNewFolder), mk(t('files.ctx_new_file'), newFile), mk(t('files.ctx_upload'), triggerUpload)]
  if (clip.value) items.push(mk(t('files.ctx_paste'), pasteHere))
  items.push({ sep: true }, mk(t('files.ctx_refresh'), () => load(cwd.value)))
  showCtxAt(evt.clientX, evt.clientY, '', items)
}

// ---- properties modal ----
function propsRows(e) {
  if (!e) return []
  const typeLabel = e.is_link ? t('files.props_v_symlink') : e.is_dir ? t('files.props_v_folder') : t('files.props_v_file')
  const rows = [
    { k: t('files.props_k_name'), v: safeName(e.name) },
    { k: t('files.props_k_path'), v: e.path },
    { k: t('files.props_k_type'), v: typeLabel },
  ]
  if (!e.is_dir) rows.push({ k: t('files.props_k_size'), v: formatSize(e.size) })
  rows.push({ k: t('files.props_k_modified'), v: formatDate(e.modified_at) })
  if (e.owner) rows.push({ k: t('files.props_k_owner'), v: e.owner })
  rows.push({ k: t('files.props_k_mode'), v: e.mode })
  return rows
}
</script>

<template>
  <div style="display:flex;flex-direction:column;gap:12px">
    <div class="fb-toolbar">
      <div class="fb-pathbox">
        <button type="button" class="fb-up-btn" :title="t('files.parent_title')" @click="goUp">
          <Icon name="arrow-up" :size="14" />
        </button>
        <div class="fb-crumbs">
          <div v-for="c in crumbs" :key="c.key" class="fb-crumb">
            <button type="button" class="fb-crumb-btn" :style="{ fontWeight: c.isLast ? 800 : 600, color: c.isLast ? 'var(--text)' : 'var(--text2)' }" @click="c.go">{{ c.label }}</button>
            <Icon name="chevron-right" :size="12" v-if="!c.isLast" stroke="var(--text3)" />
          </div>
        </div>
      </div>
      <div class="fb-filter">
        <Icon name="search" :size="14" stroke="var(--text3)" />
        <input ref="filterEl" :aria-label="t('files.filter_placeholder')" v-model="query" type="text" :placeholder="t('files.filter_placeholder')" @keydown.esc="leaveFilter">
        <span class="fb-filter-key" aria-hidden="true">{{ modKey }}F</span>
      </div>
      <button type="button" class="fb-hiddenbtn" :aria-pressed="showHidden"
              :style="{ borderColor: showHidden ? 'var(--brand)' : 'var(--border2)', background: showHidden ? 'var(--brand-soft)' : 'var(--surface)', color: showHidden ? 'var(--brand-text)' : 'var(--text2)' }"
              :title="t(showHidden ? 'files.hidden_toggle_hide' : 'files.hidden_toggle_show', { mod: modKey })"
              @click="toggleShowHidden">
        <Icon :name="showHidden ? 'eye' : 'eye-off'" :size="16" />
        <span class="fb-hiddenbtn-label">.*</span>
        <span v-if="hiddenCount" class="fb-hiddenbtn-count" :style="{ background: showHidden ? 'var(--brand-fill)' : 'var(--surface3)', color: showHidden ? 'var(--on-brand)' : 'var(--text3)' }">{{ hiddenCount }}</span>
      </button>
      <div class="fb-viewtoggle">
        <button type="button" :style="{ background: view === 'list' ? 'var(--surface)' : 'transparent', color: view === 'list' ? 'var(--brand)' : 'var(--text3)' }" :title="t('files.view_list')" :aria-label="t('files.view_list')" :aria-pressed="view === 'list'" @click="setView('list')">
          <Icon name="list" :size="16" />
        </button>
        <button type="button" :style="{ background: view === 'grid' ? 'var(--surface)' : 'transparent', color: view === 'grid' ? 'var(--brand)' : 'var(--text3)' }" :title="t('files.view_grid')" :aria-label="t('files.view_grid')" :aria-pressed="view === 'grid'" @click="setView('grid')">
          <Icon name="layout-grid" :size="16" />
        </button>
      </div>
      <div class="fb-uploadwrap">
        <button type="button" class="fb-toolbtn fb-uploadbtn" :disabled="isList" @click="toggleUpMenu">
          <Icon name="upload" :size="16" />
          {{ t('files.upload_button') }}
          <Icon name="chevron-down" :size="12" class="caret" :class="{ open: upMenuOpen }" />
        </button>
        <div v-if="upMenuOpen" class="fb-uploadmenu" @click.stop>
          <button type="button" class="fb-uploadmenu-item" @click="triggerUpload">
            <Icon name="file" :size="16" stroke="var(--text3)" />
            {{ t('files.upload_files_option') }}
          </button>
          <button type="button" class="fb-uploadmenu-item" @click="triggerFolderUpload">
            <Icon name="folder" :size="16" stroke="var(--text3)" />
            {{ t('files.upload_folder_option') }}
          </button>
        </div>
      </div>
      <button type="button" class="fb-toolbtn-primary" :disabled="isList" @click="openNewFolder">
        <Icon name="plus" :size="16" stroke="var(--on-brand)" />
        {{ t('files.new_folder_button') }}
      </button>
      <input ref="fileInputEl" type="file" multiple style="display:none" @change="onFileInputChange">
      <input ref="folderInputEl" type="file" webkitdirectory directory multiple style="display:none" @change="onFolderInputChange">
    </div>

    <div v-if="uploads.length" class="fb-uploads">
      <div class="fb-uploads-title">
        <span>{{ t('files.uploading_to', { path: uploads[0].dir }) }}</span>
        <button v-if="uploadsActive" type="button" class="link-btn" @click="cancelUploads">{{ t('files.upload_cancel') }}</button>
      </div>
      <div v-for="u in uploads" :key="u.id" class="fb-upload-row">
        <div class="fb-upload-name">{{ u.name }}</div>
        <div class="fb-upload-track"><div class="fb-upload-fill" :style="{ width: u.pct + '%', background: uploadColor(u) }"></div></div>
        <div class="fb-upload-label" :style="{ color: uploadColor(u) }">{{ uploadLabel(u) }}</div>
      </div>
    </div>

    <div v-if="archiveOps.length" class="fb-uploads">
      <div class="fb-uploads-title">{{ t('files.archive_progress_title') }}</div>
      <div v-for="o in archiveOps" :key="o.id" class="fb-upload-row">
        <div class="fb-upload-name">{{ o.name }}</div>
        <div class="fb-upload-track"><div class="fb-upload-fill fb-upload-fill-indeterminate"></div></div>
        <div class="fb-upload-label">{{ t(o.kind === 'compress' ? 'files.compress_label' : 'files.extract_label') }}</div>
      </div>
    </div>

    <div class="fb-card" :class="{ dragover: dragOver }" @dragover.prevent="!isList && (dragOver = true)" @dragleave="dragOver = false" @drop.prevent="onDrop">
      <template v-if="view === 'list'">
        <div class="fb-table-scroll" @contextmenu="openBackgroundMenu"><div class="fb-table-min">
          <div class="fb-thead">
            <div class="fb-th-sort" role="button" tabindex="0" @click="setSort('name')" @keydown.enter.stop="setSort('name')">{{ t('files.col_name') }} {{ sortArrow('name') }}</div>
            <div class="fb-th-sort" role="button" tabindex="0" style="text-align:right" @click="setSort('size')" @keydown.enter.stop="setSort('size')">{{ t('files.col_size') }} {{ sortArrow('size') }}</div>
            <div class="fb-th-sort" role="button" tabindex="0" @click="setSort('modified')" @keydown.enter.stop="setSort('modified')">{{ t('files.col_modified') }} {{ sortArrow('modified') }}</div>
            <div>{{ t('files.col_owner') }}</div>
            <div>{{ t('files.col_mode') }}</div>
            <div></div>
          </div>
          <div v-for="(e, i) in filteredEntries" :key="e.path" :data-row="i" class="fb-row" :style="{ background: isSelected(e) ? 'var(--brand-soft)' : 'transparent' }"
               @click="onRowClick(e, $event)" @dblclick="onRowDbl(e)" @contextmenu="openRowContextMenu($event, e)">
            <div class="fb-row-name">
              <Icon :name="iconFor(e).icon" :size="18" :stroke="iconFor(e).color" />
              <input v-if="renamingPath === e.path" id="fb-rename-input" v-model="renameValue" :aria-label="t('files.ctx_rename')" class="fb-row-rename" @click.stop
                     @keydown.enter="submitRename(e)" @keydown.esc="cancelRename" @blur="submitRename(e)">
              <span v-else class="fb-row-label" :style="{ fontWeight: e.is_dir ? 700 : 600 }"><bdi>{{ safeName(e.name) }}</bdi></span>
              <span v-if="e.share_name" class="fb-badge-shared" :style="shareBadgeStyle(e)" :title="shareBadgeTitle(e)">
                <Icon name="share-2" :size="12" />
                {{ e.share_name }}
              </span>
            </div>
            <div class="fb-cell-size">{{ e.is_dir ? '—' : formatSize(e.size) }}</div>
            <div class="fb-cell-mono">{{ formatDate(e.modified_at) }}</div>
            <div class="fb-cell-mono">{{ e.owner || '—' }}</div>
            <div class="fb-cell-mode" :style="{ color: modeColor(e.mode, e.is_link) }">{{ e.mode }}</div>
            <div>
              <button type="button" class="fb-row-menu" :title="t('files.actions_title')" @click="openRowMenuButton($event, e)">
                <Icon name="ellipsis-vertical" :size="16" />
              </button>
            </div>
          </div>
          <div style="min-height:40px"></div>
        </div></div>
      </template>

      <template v-else>
        <div class="fb-grid" @contextmenu="openBackgroundMenu">
          <div v-for="(e, i) in filteredEntries" :key="e.path" :data-row="i" class="fb-gcard" :style="{ borderColor: isSelected(e) ? 'var(--brand)' : 'var(--border)', background: isSelected(e) ? 'var(--brand-soft)' : 'transparent' }"
               @click="onRowClick(e, $event)" @dblclick="onRowDbl(e)" @contextmenu="openRowContextMenu($event, e)">
            <span v-if="e.share_name" class="fb-gcard-shared" :style="shareBadgeStyle(e)" :title="shareBadgeTitle(e)">
              <Icon name="share-2" :size="12" />
            </span>
            <Icon :name="iconFor(e).icon" :size="32" :stroke="iconFor(e).color" />
            <input v-if="renamingPath === e.path" id="fb-rename-input" v-model="renameValue" :aria-label="t('files.ctx_rename')" class="fb-gcard-rename" @click.stop
                   @keydown.enter="submitRename(e)" @keydown.esc="cancelRename" @blur="submitRename(e)">
            <div v-else class="fb-gcard-label"><bdi>{{ safeName(e.name) }}</bdi></div>
            <div class="fb-gcard-size">{{ e.is_dir ? '—' : formatSize(e.size) }}</div>
          </div>
        </div>
      </template>

      <LoadState v-if="state !== 'ready'" :failed="state === 'failed'" @retry="load(pathInUrl())" />
      <div v-else-if="isEmpty" class="fb-empty" @contextmenu="openBackgroundMenu">
        <Icon name="folder" :size="40" stroke="var(--text3)" />
        <div class="fb-empty-title">{{ query ? t('files.empty_filtered_title') : t('files.empty_title') }}</div>
        <div class="fb-empty-body">{{ query ? t('files.empty_filtered_body', { query }) : t('files.empty_body') }}</div>
      </div>

      <div class="fb-footer">
        <span>{{ countLabel }}</span>
        <span>·</span>
        <span>{{ cwd }}</span>
        <span v-if="shareNameHere" class="fb-footer-shared" :style="shareBadgeStyle({ share_name: shareNameHere })">
          <Icon name="check" :size="12" bold />
          {{ t('files.footer_shared', { name: shareNameHere }) }}
        </span>
        <div style="flex:1"></div>
        <span v-if="clip" style="color:var(--brand-text);font-weight:700">{{ t('files.clipboard_label') }}: {{ clipLabel }}</span>
        <button type="button" class="fb-shortcutsbtn" :class="{ open: keysOpen }" :title="t('files.shortcuts_button')" @click="toggleKeys">
          <Icon name="keyboard" :size="14" />
          {{ t('files.shortcuts_button') }}
        </button>
      </div>

      <Teleport to="body">
        <div v-if="keysOpen" class="modal-overlay" v-modal="() => { keysOpen = false }">
          <div class="modal-card fb-shortcuts-modal">
            <div class="fb-shortcuts-modal-header">
              <Icon name="keyboard" :size="18" stroke="var(--text2)" />
              <div class="fb-shortcuts-modal-title">{{ t('files.shortcuts_title') }}</div>
              <button type="button" class="fb-shortcuts-modal-close" :title="t('files.shortcuts_close_hint')" @click="keysOpen = false">
                <Icon name="x" :size="16" />
              </button>
            </div>
            <div class="fb-shortcuts-modal-body">
              <div v-for="k in shortcuts" :key="k.id" class="fb-shortcuts-modal-row">
                <span class="fb-shortcuts-modal-label">{{ k.label }}</span>
                <span class="fb-shortcuts-modal-keys">
                  <span v-for="(kk, i) in k.keys" :key="i" class="fb-shortcuts-modal-key">{{ kk }}</span>
                </span>
              </div>
            </div>
            <div class="fb-shortcuts-modal-note">{{ t('files.hint_rightclick') }}</div>
          </div>
        </div>
      </Teleport>
    </div>

    <div class="fb-note">
      <Icon name="info" :size="16" stroke="var(--text3)" />
      <div class="fb-note-text">{{ t(sambaStatus.allowed_dirs.includes('/') ? 'files.boundary_note_all' : 'files.boundary_note') }}</div>
    </div>
  </div>

  <!-- New folder -->
  <div v-if="newFolderOpen" class="modal-overlay" v-modal="() => { newFolderOpen = false }">
    <div class="modal-card form">
      <form @submit.prevent="submitNewFolder">
        <div class="modal-form-header">
          <div class="modal-form-title">{{ t('files.newfolder_title') }}</div>
          <div class="modal-form-sub">{{ t('files.newfolder_sub', { path: cwd }) }}</div>
        </div>
        <div class="modal-form-body">
          <label class="field">
            <span>{{ t('files.newfolder_label') }}</span>
            <input v-model="newFolderName" type="text" autocomplete="off" spellcheck="false" :placeholder="t('files.newfolder_placeholder')" required>
          </label>
        </div>
        <div class="modal-form-footer">
          <button type="button" class="btn btn-secondary" @click="newFolderOpen = false">{{ t('app.cancel') }}</button>
          <button type="submit" class="btn btn-primary" :disabled="submitNewFolder.busy.value">{{ t('files.newfolder_submit') }}</button>
        </div>
      </form>
    </div>
  </div>

  <!-- Permissions -->
  <div v-if="permItems" class="modal-overlay" v-modal="closePermissions">
    <div class="modal-card form">
      <form @submit.prevent="submitPermissions">
        <div class="modal-form-header">
          <div class="modal-form-title">{{ t('files.perm_title') }}</div>
          <div class="modal-form-sub">{{ permSub }}</div>
        </div>
        <div class="modal-form-body">
          <label class="field">
            <span>{{ t('files.perm_mode_label') }}</span>
            <input :value="permMode" @input="onPermModeInput" type="text" inputmode="numeric" autocomplete="off" spellcheck="false" maxlength="3" minlength="3" placeholder="770" style="font-family:var(--mono);max-width:110px" required>
            <span v-if="permHint" class="field-hint">{{ permHint }}</span>
          </label>
          <label class="field">
            <span>{{ t('files.perm_owner_label') }}</span>
            <input v-model="permOwner" type="text" autocomplete="off" spellcheck="false" :placeholder="t('files.perm_owner_placeholder')" style="font-family:var(--mono)">
          </label>
          <div class="modal-form-note">
            <Icon name="info" :size="16" stroke="var(--info)" />
            <span>{{ t('files.perm_note') }}</span>
          </div>
        </div>
        <div class="modal-form-footer">
          <button type="button" class="btn btn-secondary" @click="closePermissions">{{ t('app.cancel') }}</button>
          <button type="submit" class="btn btn-primary" :disabled="submitPermissions.busy.value">{{ t('files.perm_apply') }}</button>
        </div>
      </form>
    </div>
  </div>

  <!-- Properties -->
  <div v-if="propsItem" class="modal-overlay" v-modal="() => { propsItem = null }">
    <div class="modal-card form">
      <div class="modal-form-header" style="display:flex;align-items:center;gap:11px">
        <div class="modal-form-title" style="flex:1;min-width:0;white-space:nowrap;overflow:hidden;text-overflow:ellipsis">{{ safeName(propsItem.name) }}</div>
        <button type="button" class="editor-modal-close" :title="t('common.close')" :aria-label="t('common.close')" @click="propsItem = null">
          <Icon name="x" :size="14" />
        </button>
      </div>
      <div class="modal-form-body">
        <div v-for="row in propsRows(propsItem)" :key="row.k" class="fb-props-row">
          <div class="fb-props-k">{{ row.k }}</div>
          <div class="fb-props-v">{{ row.v }}</div>
        </div>
      </div>
      <div class="modal-form-footer">
        <button type="button" class="btn btn-secondary" @click="openPermissionsFromProps">{{ t('files.properties_edit_permissions') }}</button>
        <button type="button" class="btn btn-primary" @click="propsItem = null">{{ t('files.properties_close') }}</button>
      </div>
    </div>
  </div>

  <ShareWizard
    v-if="wizardOpen"
    :edit-share="wizardEditShare"
    :initial-path="wizardInitialPath"
    :users="usersForWizard"
    :groups="groupsForWizard"
    :existing-names="existingShareNames"
    :allowed-dirs="sambaStatus.allowed_dirs"
    @close="wizardOpen = false; wizardEditShare = null"
    @saved="onWizardSaved"
  />

  <TextEditorModal
    v-if="editorItem"
    :path="editorItem.path"
    :name="editorItem.name"
    :content="editorItem.content"
    :size="editorItem.size"
    :mode="editorItem.mode"
    :writable="editorItem.writable"
    :encoding="editorItem.encoding"
    :hash="editorItem.hash"
    @close="closeEditor"
    @saved="onEditorSaved"
  />
</template>
