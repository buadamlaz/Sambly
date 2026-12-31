<script setup>
import { ref, computed, nextTick, onMounted } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useToast } from '../toast'
import { useConfirm } from '../confirm'
import { useSettings } from '../settings'
import { once } from '../busy'
import PasswordField from '../components/PasswordField.vue'
import LoadState from '../components/LoadState.vue'

const { t } = useI18n()
const { show: toast } = useToast()
const { show: confirmShow } = useConfirm()
const { formatDate } = useSettings()
const route = useRoute()
const router = useRouter()

const tab = ref('users')
const query = ref('')
const users = ref([])
const groups = ref([])
const selectedUser = ref(null)
const selectedGroup = ref(null)

function initials(name) {
  return (name || '?').replace(/^@/, '').slice(0, 2).toUpperCase()
}

// Live-sanitizing username/group-name fields: strips
// anything outside this set as you type -- keeps a name from ever
// reaching the server in a shape ValidUnixName would reject anyway.
//
// Sets event.target.value directly rather than relying on a :value
// binding to fight back through Vue's own patch cycle -- v-model's
// text-input directive can skip re-syncing the DOM value against a
// controlled ref while the element still has focus (an optimization
// against fighting IME composition/cursor position), which silently
// let invalid characters survive here when tested against fast
// synthetic keystrokes. Writing to the DOM node in the same handler
// that reads it has no such race.
function sanitizeUnixNameInput(e, target) {
  const clean = e.target.value.replace(/[^a-z0-9_-]/g, '')
  e.target.value = clean
  target.value = clean
}
function onCreateUsernameInput(e) { sanitizeUnixNameInput(e, createUsername) }
function onNewGroupNameInput(e) { sanitizeUnixNameInput(e, newGroupName) }

function switchTab(next) {
  tab.value = next
  // A search left over from the other tab would otherwise filter the
  // new list against text that was never meant for it -- switching to
  // Groups right after searching a username hid every group, which
  // looked exactly like "groups aren't listed."
  query.value = ''
}

const filteredUsers = computed(() => {
  const q = query.value.trim().toLowerCase()
  return users.value
    .filter((u) => !q || u.username.toLowerCase().includes(q))
    .sort((a, b) => a.username.localeCompare(b.username))
})
const filteredGroups = computed(() => {
  const q = query.value.trim().toLowerCase()
  return groups.value
    .filter((g) => !q || g.name.toLowerCase().includes(q))
    .sort((a, b) => b.members.length - a.members.length || a.name.localeCompare(b.name))
})

const currentUser = computed(() => users.value.find((u) => u.username === selectedUser.value) || null)
const currentGroup = computed(() => groups.value.find((g) => g.name === selectedGroup.value) || null)

// The details stand above or beside a list that may be long.
function showDetail() {
  nextTick(() => document.querySelector('.ug-grid > :last-child')?.scrollIntoView({ block: 'nearest' }))
}
function pickUser(u) { selectedUser.value = u.username; showDetail() }
function pickGroup(g) { selectedGroup.value = g.name; showDetail() }

const toggleUser = once(async (u) => {
  const nextEnabled = !u.enabled
  try {
    await api.post(`/api/v1/samba/users/${encodeURIComponent(u.username)}/${nextEnabled ? 'enable' : 'disable'}`)
    u.enabled = nextEnabled
    toast(nextEnabled ? t('users.enabled_toast_title') : t('users.disabled_toast_title'), u.username, nextEnabled ? 'ok' : 'warn')
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
})


function confirmDeleteUser(u) {
  confirmShow({
    title: t('users.confirm_delete_title', { username: u.username }),
    body: t('users.confirm_delete_body'),
    detail: `smbpasswd -x ${u.username}`,
    actionLabel: t('users.delete_account'),
    color: 'var(--err)', soft: 'var(--err-soft)', icon: 'trash-2',
    dangerous: true,
    onConfirm: async () => {
      try {
        const res = await api.post(`/api/v1/samba/users/${encodeURIComponent(u.username)}/delete-auth`)
        users.value = users.value.filter((x) => x.username !== u.username)
        if (selectedUser.value === u.username) selectedUser.value = null
        toast(t('users.deleted_toast_title'), u.username, 'warn')
        confirmDeleteUnix(u.username, res.managed)
      } catch (err) {
        toast(t('common.error_title'), err.message, 'err')
      }
    },
  })
}

function confirmDeleteUnix(username, managed) {
  confirmShow({
    title: t('users.confirm_delete_unix_title'),
    body: t('users.confirm_delete_unix_body'),
    detail: `userdel ${username}`,
    actionLabel: t('users.delete_unix_account'),
    color: 'var(--err)', soft: 'var(--err-soft)', icon: 'trash-2',
    // Not "dangerous": with those questions turned off, one click would delete
    // two accounts.
    onConfirm: async () => {
      try {
        await api.post(`/api/v1/samba/users/${encodeURIComponent(username)}/delete-unix`)
        toast(t('users.unix_deleted_toast_title'), username, 'warn')
      } catch (err) {
        toast(t('common.error_title'), err.message, 'err')
      }
    },
    onCancel: () => { if (managed) toast(t('users.unix_kept_toast'), t('users.unix_kept_body'), 'info') },
  })
}

const addMemberInput = ref('')
// As the admin types, offer non-member usernames that
// match, so adding someone doesn't require typing their full name
// exactly right.
const memberSuggestions = computed(() => {
  const q = addMemberInput.value.trim().toLowerCase()
  if (!q || !currentGroup.value) return []
  const existing = currentGroup.value.members
  return users.value
    .map((u) => u.username)
    .filter((name) => !existing.includes(name) && name.toLowerCase().includes(q))
    .slice(0, 5)
})
const addMember = once(async (group, pick) => {
  const username = (pick || addMemberInput.value).trim()
  if (!username) return
  try {
    await api.post(`/api/v1/samba/groups/${encodeURIComponent(group)}/members/${encodeURIComponent(username)}`)
    const g = groups.value.find((x) => x.name === group)
    if (g && !g.members.includes(username)) g.members.push(username)
    addMemberInput.value = ''
    toast(t('users.member_added_toast'), `${username} → @${group}`, 'ok')
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
})
async function removeMember(group, username) {
  try {
    await api.del(`/api/v1/samba/groups/${encodeURIComponent(group)}/members/${encodeURIComponent(username)}`)
    const g = groups.value.find((x) => x.name === group)
    if (g) g.members = g.members.filter((m) => m !== username)
    toast(t('users.member_removed_toast'), `${username} → @${group}`, 'warn')
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
}

// The same from the other side (driven by a user's own groups instead of a
// group's own members) -- adding/removing here hits the exact same
// membership endpoint pickGroup's add/removeMember use.
const currentUserGroups = computed(() => {
  if (!currentUser.value) return []
  return groups.value.filter((g) => g.members.includes(currentUser.value.username))
})
const addGroupInput = ref('')
const groupSuggestions = computed(() => {
  const q = addGroupInput.value.trim().toLowerCase().replace(/^@/, '')
  if (!q || !currentUser.value) return []
  const username = currentUser.value.username
  return groups.value
    .filter((g) => !g.members.includes(username))
    .map((g) => g.name)
    .filter((name) => name.toLowerCase().includes(q))
    .slice(0, 5)
})
const addUserToGroup = once(async (pick) => {
  if (!currentUser.value) return
  const groupName = (pick || addGroupInput.value.trim().replace(/^@/, '')).trim()
  if (!groupName) return
  const username = currentUser.value.username
  try {
    await api.post(`/api/v1/samba/groups/${encodeURIComponent(groupName)}/members/${encodeURIComponent(username)}`)
    const g = groups.value.find((x) => x.name === groupName)
    if (g && !g.members.includes(username)) g.members.push(username)
    addGroupInput.value = ''
    toast(t('users.member_added_toast'), `${username} → @${groupName}`, 'ok')
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
})
async function removeUserFromGroup(groupName) {
  if (!currentUser.value) return
  const username = currentUser.value.username
  try {
    await api.del(`/api/v1/samba/groups/${encodeURIComponent(groupName)}/members/${encodeURIComponent(username)}`)
    const g = groups.value.find((x) => x.name === groupName)
    if (g) g.members = g.members.filter((m) => m !== username)
    toast(t('users.member_removed_toast'), `${username} → @${groupName}`, 'warn')
  } catch (err) {
    toast(t('common.error_title'), err.message, 'err')
  }
}

// ---- Create user modal ----
const createModalOpen = ref(false)
const createUsername = ref('')
const createPassword = ref('')
const createPasswordConfirm = ref('')
const createGroups = ref([])
const createError = ref(null)
function openCreateModal() {
  createUsername.value = ''
  createPassword.value = ''
  createPasswordConfirm.value = ''
  createGroups.value = []
  createError.value = null
  createModalOpen.value = true
}
function toggleCreateGroup(name) {
  createGroups.value = createGroups.value.includes(name)
    ? createGroups.value.filter((g) => g !== name)
    : createGroups.value.concat(name)
}
const submitCreate = once(async () => {
  createError.value = null
  if (createPassword.value !== createPasswordConfirm.value) {
    createError.value = { message: t('users.password_mismatch') }
    return
  }
  try {
    const res = await api.post('/api/v1/samba/users', {
      username: createUsername.value.trim(),
      password: createPassword.value,
    })
    users.value.push({ username: res.username, enabled: res.enabled, password_last_set: res.password_last_set, managed: res.managed })

    for (const groupName of createGroups.value) {
      try {
        await api.post(`/api/v1/samba/groups/${encodeURIComponent(groupName)}/members/${encodeURIComponent(res.username)}`)
        const g = groups.value.find((x) => x.name === groupName)
        if (g && !g.members.includes(res.username)) g.members.push(res.username)
      } catch (err) {
        toast(t('common.error_title'), err.message, 'err')
      }
    }

    createModalOpen.value = false
    selectedUser.value = res.username
    tab.value = 'users'
    toast(t('users.created_toast_title'), res.username, 'ok')
  } catch (err) {
    createError.value = err
  }
})

// ---- Change password modal ----
const passwordModalOpen = ref(false)
const passwordModalUsername = ref('')
const newPassword = ref('')
const newPasswordConfirm = ref('')
const passwordError = ref(null)
function openPasswordModal(u) {
  passwordModalUsername.value = u.username
  newPassword.value = ''
  newPasswordConfirm.value = ''
  passwordError.value = null
  passwordModalOpen.value = true
}
const submitPasswordChange = once(async () => {
  passwordError.value = null
  if (newPassword.value !== newPasswordConfirm.value) {
    passwordError.value = { message: t('users.password_mismatch') }
    return
  }
  try {
    const res = await api.post(`/api/v1/samba/users/${encodeURIComponent(passwordModalUsername.value)}/password`, { password: newPassword.value })
    const u = users.value.find((x) => x.username === passwordModalUsername.value)
    if (u) u.password_last_set = res.password_last_set
    passwordModalOpen.value = false
    toast(t('users.password_changed_toast'), passwordModalUsername.value, 'ok')
  } catch (err) {
    passwordError.value = err
  }
})

// ---- Create group modal ----
const createGroupModalOpen = ref(false)
const newGroupName = ref('')
const createGroupError = ref(null)
function openCreateGroupModal() {
  newGroupName.value = ''
  createGroupError.value = null
  createGroupModalOpen.value = true
}
const submitCreateGroup = once(async () => {
  createGroupError.value = null
  try {
    const res = await api.post('/api/v1/samba/groups', { name: newGroupName.value.trim() })
    groups.value.push({ name: res.name, gid: res.gid, members: [] })
    createGroupModalOpen.value = false
    selectedGroup.value = res.name
    toast(t('users.group_created_toast'), res.name, 'ok')
  } catch (err) {
    createGroupError.value = err
  }
})

function confirmDeleteGroup(g) {
  confirmShow({
    title: t('users.confirm_delete_group_title', { name: g.name }),
    body: t('users.confirm_delete_group_body'),
    detail: `groupdel ${g.name}`,
    actionLabel: t('users.delete_group'),
    color: 'var(--err)', soft: 'var(--err-soft)', icon: 'trash-2',
    dangerous: true,
    onConfirm: async () => {
      try {
        await api.del(`/api/v1/samba/groups/${encodeURIComponent(g.name)}`)
        groups.value = groups.value.filter((x) => x.name !== g.name)
        if (selectedGroup.value === g.name) selectedGroup.value = null
        toast(t('users.group_deleted_toast'), g.name, 'warn')
      } catch (err) {
        toast(t('common.error_title'), err.message, 'err')
      }
    },
  })
}

const state = ref('loading')
async function load() {
  try {
    const [usersData, groupsData] = await Promise.all([
      api.get('/api/v1/samba/users'),
      api.get('/api/v1/samba/groups'),
    ])
    users.value = usersData.users
    // Defensive: the API always sends [], but never trust a JSON null
    // here again -- .length/.includes on it throws and silently kills
    // the whole render with no visible error.
    groups.value = (groupsData.groups || []).map((g) => ({ ...g, members: g.members || [] }))
    state.value = 'ready'
  } catch (err) {
    if (state.value !== 'ready') state.value = 'failed'
    toast(t('common.error_title'), err.message, 'err')
  }
}

onMounted(async () => {
  await load()
  // Dashboard's "Add Samba user" quick action links here with ?new=1
  // instead of duplicating the create-user modal on the Dashboard itself.
  if (route.query.new === '1') {
    openCreateModal()
    router.replace({ query: {} })
  }
})
</script>

<template>
  <div class="ug-toolbar">
    <div class="chip-group">
      <button type="button" :class="{ active: tab === 'users' }" :aria-pressed="tab === 'users'" @click="switchTab('users')">{{ t('users.tab_users') }} {{ users.length }}</button>
      <button type="button" :class="{ active: tab === 'groups' }" :aria-pressed="tab === 'groups'" @click="switchTab('groups')">{{ t('users.tab_groups') }} {{ groups.length }}</button>
    </div>
    <div class="ug-search">
      <Icon name="search" :size="14" stroke="var(--text3)" />
      <input v-model="query" type="text" :aria-label="tab === 'users' ? t('users.filter_users') : t('users.filter_groups')" :placeholder="tab === 'users' ? t('users.filter_users') : t('users.filter_groups')">
    </div>
    <div style="flex:1"></div>
    <template v-if="tab === 'users'">
      <button type="button" class="btn btn-primary" @click="openCreateModal">
        <Icon name="plus" :size="16" stroke="var(--on-brand)" />
        <span>{{ t('users.add_user_button') }}</span>
      </button>
    </template>
    <button v-else type="button" class="btn btn-primary" @click="openCreateGroupModal">
      <Icon name="plus" :size="16" stroke="var(--on-brand)" />
      <span>{{ t('users.create_group_button') }}</span>
    </button>
  </div>

  <div class="ug-grid">
    <div class="card">
      <LoadState v-if="state !== 'ready'" :failed="state === 'failed'" @retry="load" />
      <template v-else-if="tab === 'users'">
        <div v-if="!filteredUsers.length" class="ug-list-empty">{{ users.length ? t('users.no_matches') : t('users.empty_title') }}</div>
        <div v-for="u in filteredUsers" :key="u.username" class="ug-row" :class="{ active: selectedUser === u.username }" tabindex="0" role="button" @click="pickUser(u)" @keydown.enter="pickUser(u)" @keydown.space.prevent="pickUser(u)">
          <div class="ug-avatar" :style="{ background: u.enabled ? 'var(--brand-soft)' : 'var(--surface3)', color: u.enabled ? 'var(--brand-text)' : 'var(--text3)' }">{{ initials(u.username) }}</div>
          <div class="ug-row-body">
            <div class="ug-row-name">
              <span>{{ u.username }}</span>
              <span v-if="!u.enabled" class="ug-badge ug-badge-disabled">{{ t('users.disabled_badge') }}</span>
            </div>
            <div class="ug-row-sub">{{ u.password_last_set ? t('users.password_last_set') + ': ' + formatDate(u.password_last_set) : t('users.no_password_info') }}</div>
          </div>
        </div>
      </template>
      <template v-else>
        <div v-if="!filteredGroups.length" class="ug-list-empty">{{ groups.length ? t('users.no_matches') : t('users.no_groups') }}</div>
        <div v-for="g in filteredGroups" :key="g.name" class="ug-row" :class="{ active: selectedGroup === g.name }" tabindex="0" role="button" @click="pickGroup(g)" @keydown.enter="pickGroup(g)" @keydown.space.prevent="pickGroup(g)">
          <div class="ug-avatar" style="background:var(--surface3);color:var(--ram-text)">{{ initials(g.name) }}</div>
          <div class="ug-row-body">
            <div class="ug-row-name"><span>@{{ g.name }}</span></div>
            <div class="ug-row-sub">{{ t('users.member_count', { count: g.members.length }) }}</div>
          </div>
        </div>
      </template>
    </div>

    <div class="card">
      <template v-if="tab === 'users' && currentUser">
        <div class="ug-detail-head">
          <div class="ug-detail-avatar" :style="{ background: currentUser.enabled ? 'var(--brand-soft)' : 'var(--surface3)', color: currentUser.enabled ? 'var(--brand-text)' : 'var(--text3)' }">{{ initials(currentUser.username) }}</div>
          <div style="flex:1;min-width:0">
            <div class="ug-detail-name">
              {{ currentUser.username }}
            </div>
            <div class="ug-detail-sub">{{ currentUser.enabled ? t('users.state_enabled') : t('users.state_disabled') }}</div>
          </div>
          <button type="button" class="settings-action-btn" :disabled="toggleUser.busy.value" @click="toggleUser(currentUser)">
            {{ currentUser.enabled ? t('users.disable_account') : t('users.enable_account') }}
          </button>
        </div>
        <div class="ug-detail-body">
          <div>
            <div class="ug-section-label">{{ t('users.group_membership_section') }}</div>
            <div class="ug-chip-row">
              <span v-if="!currentUserGroups.length" style="font-size:11.5px;font-weight:600;color:var(--text3)">{{ t('users.no_group_membership') }}</span>
              <span v-for="g in currentUserGroups" :key="g.name" class="ug-chip">
                @{{ g.name }}
                <button type="button" :aria-label="t('common.remove', { name: '@' + g.name })" class="ug-chip-remove" @click="removeUserFromGroup(g.name)">×</button>
              </span>
            </div>
            <div class="ug-add-row">
              <div class="ug-suggest-wrap">
                <input v-model="addGroupInput" type="text" autocomplete="off" :placeholder="t('users.add_to_group_placeholder')" :aria-label="t('users.add_to_group_placeholder')" @keydown.enter="addUserToGroup()">
                <div v-if="groupSuggestions.length" class="ug-suggest-list">
                  <button type="button" v-for="s in groupSuggestions" :key="s" class="ug-suggest-item" @click="addUserToGroup(s)">
                    <span>@{{ s }}</span>
                    <span class="ug-suggest-add">{{ t('users.add_button') }}</span>
                  </button>
                </div>
              </div>
              <button type="button" @click="addUserToGroup()">{{ t('users.add_button') }}</button>
            </div>
          </div>
          <div>
            <div class="ug-section-label">{{ t('users.account_section') }}</div>
            <div class="ug-fact-row"><div class="ug-fact-k">{{ t('users.fact_state') }}</div><div class="ug-fact-v">{{ currentUser.enabled ? t('users.state_enabled') : t('users.state_disabled') }}</div></div>
            <div class="ug-fact-row"><div class="ug-fact-k">{{ t('users.fact_password') }}</div><div class="ug-fact-v">{{ currentUser.password_last_set ? formatDate(currentUser.password_last_set) : t('users.no_password_info') }}</div></div>
          </div>
          <div class="modal-form-note">
            <Icon name="lock" :size="16" stroke="var(--info)" />
            <span>{{ t('users.password_notice') }}</span>
          </div>
          <div style="display:flex;flex-wrap:wrap;gap:9px">
            <button type="button" class="btn btn-secondary" @click="openPasswordModal(currentUser)">{{ t('users.change_password') }}</button>
            <button type="button" class="btn btn-secondary btn-danger" @click="confirmDeleteUser(currentUser)">{{ t('users.delete_account') }}</button>
          </div>
        </div>
      </template>

      <template v-else-if="tab === 'groups' && currentGroup">
        <div class="ug-detail-head">
          <div class="ug-detail-avatar" style="background:var(--surface3);color:var(--ram-text)">{{ initials(currentGroup.name) }}</div>
          <div style="flex:1;min-width:0">
            <div class="ug-detail-name">@{{ currentGroup.name }}</div>
            <div class="ug-detail-sub">{{ t('users.member_count', { count: currentGroup.members.length }) }}</div>
          </div>
        </div>
        <div class="ug-detail-body">
          <div>
            <div class="ug-section-label">{{ t('users.members_section') }}</div>
            <div class="ug-chip-row">
              <span v-if="!currentGroup.members.length" style="font-size:11.5px;font-weight:600;color:var(--text3)">{{ t('users.no_members') }}</span>
              <span v-for="m in currentGroup.members" :key="m" class="ug-chip ug-chip-brand">
                {{ m }}
                <button type="button" :aria-label="t('common.remove', { name: m })" class="ug-chip-remove" @click="removeMember(currentGroup.name, m)">×</button>
              </span>
            </div>
            <div class="ug-add-row">
              <div class="ug-suggest-wrap">
                <input v-model="addMemberInput" type="text" autocomplete="off" :placeholder="t('users.add_member_placeholder')" :aria-label="t('users.add_member_placeholder')" @keydown.enter="addMember(currentGroup.name)">
                <div v-if="memberSuggestions.length" class="ug-suggest-list">
                  <button type="button" v-for="s in memberSuggestions" :key="s" class="ug-suggest-item" @click="addMember(currentGroup.name, s)">
                    <span>{{ s }}</span>
                    <span class="ug-suggest-add">{{ t('users.add_button') }}</span>
                  </button>
                </div>
              </div>
              <button type="button" @click="addMember(currentGroup.name)">{{ t('users.add_button') }}</button>
            </div>
          </div>
          <div class="ug-fact-row"><div class="ug-fact-k">GID</div><div class="ug-fact-v">{{ currentGroup.gid }}</div></div>
          <div style="display:flex;flex-wrap:wrap;gap:9px">
            <button type="button" class="btn btn-secondary btn-danger" @click="confirmDeleteGroup(currentGroup)">{{ t('users.delete_group') }}</button>
          </div>
        </div>
      </template>

      <div v-else class="ug-empty">
        <div class="ug-empty-title">{{ t('users.select_entry') }}</div>
        <p class="ug-empty-body">{{ t('users.select_entry_body') }}</p>
      </div>
    </div>
  </div>

  <!-- Create Samba user -->
  <div v-if="createModalOpen" class="modal-overlay" v-modal="() => { createModalOpen = false }">
    <div class="modal-card form">
      <form @submit.prevent="submitCreate">
        <div class="modal-form-header">
          <div class="modal-form-title">{{ t('users.create_title') }}</div>
          <div class="modal-form-sub">{{ t('users.create_body') }}</div>
        </div>
        <div class="modal-form-body">
          <label class="field">
            <span>{{ t('auth.username_label') }}</span>
            <input :value="createUsername" @input="onCreateUsernameInput" type="text" autocomplete="off" spellcheck="false" required minlength="1" maxlength="32">
            <span class="field-hint">{{ t('users.unix_name_hint') }}</span>
          </label>
          <label class="field">
            <span>{{ t('users.create_password_label') }}</span>
            <PasswordField v-model="createPassword" />
          </label>
          <label class="field">
            <span>{{ t('users.create_password_confirm_label') }}</span>
            <PasswordField v-model="createPasswordConfirm" />
          </label>
          <div class="field">
            <span>{{ t('users.groups_field_label') }}</span>
            <div class="chip-toggle-row">
              <button
                v-for="g in groups" :key="g.name" type="button"
                class="chip-toggle" :class="{ on: createGroups.includes(g.name) }" :aria-pressed="createGroups.includes(g.name)"
                @click="toggleCreateGroup(g.name)"
              >@{{ g.name }}</button>
              <span v-if="!groups.length" class="chip-toggle-empty">{{ t('users.no_groups_short') }}</span>
            </div>
          </div>
          <div v-if="createError" class="form-error" role="alert" style="margin-top:0">
            <Icon name="circle-alert" :size="16" stroke="var(--err)" />
            <div>
              <div class="title">{{ t('common.error_title') }}</div>
              <div class="body">{{ createError.message }}</div>
            </div>
          </div>
        </div>
        <div class="modal-form-footer">
          <button type="button" class="btn btn-secondary" @click="createModalOpen = false">{{ t('app.cancel') }}</button>
          <button type="submit" class="btn btn-primary" :disabled="submitCreate.busy.value">{{ t('users.create_submit') }}</button>
        </div>
      </form>
    </div>
  </div>

  <!-- Change password -->
  <div v-if="passwordModalOpen" class="modal-overlay" v-modal="() => { passwordModalOpen = false }">
    <div class="modal-card form">
      <form @submit.prevent="submitPasswordChange">
        <div class="modal-form-header">
          <div class="modal-form-title">{{ t('users.change_password_title', { username: passwordModalUsername }) }}</div>
          <div class="modal-form-sub">{{ t('users.change_password_body') }}</div>
        </div>
        <div class="modal-form-body">
          <label class="field">
            <span>{{ t('users.new_password_label') }}</span>
            <PasswordField v-model="newPassword" />
          </label>
          <label class="field">
            <span>{{ t('users.confirm_password_label') }}</span>
            <PasswordField v-model="newPasswordConfirm" />
          </label>
          <div v-if="passwordError" class="form-error" role="alert" style="margin-top:0">
            <Icon name="circle-alert" :size="16" stroke="var(--err)" />
            <div>
              <div class="title">{{ t('common.error_title') }}</div>
              <div class="body">{{ passwordError.message }}</div>
            </div>
          </div>
        </div>
        <div class="modal-form-footer">
          <button type="button" class="btn btn-secondary" @click="passwordModalOpen = false">{{ t('app.cancel') }}</button>
          <button type="submit" class="btn btn-primary" :disabled="submitPasswordChange.busy.value">{{ t('users.change_password') }}</button>
        </div>
      </form>
    </div>
  </div>

  <!-- Create group -->
  <div v-if="createGroupModalOpen" class="modal-overlay" v-modal="() => { createGroupModalOpen = false }">
    <div class="modal-card form">
      <form @submit.prevent="submitCreateGroup">
        <div class="modal-form-header">
          <div class="modal-form-title">{{ t('users.create_group_title') }}</div>
          <div class="modal-form-sub">{{ t('users.create_group_body') }}</div>
        </div>
        <div class="modal-form-body">
          <label class="field">
            <span>{{ t('users.group_name_label') }}</span>
            <input :value="newGroupName" @input="onNewGroupNameInput" type="text" autocomplete="off" spellcheck="false" required minlength="1" maxlength="32">
            <span class="field-hint">{{ t('users.unix_name_hint') }}</span>
          </label>
          <div v-if="createGroupError" class="form-error" role="alert" style="margin-top:0">
            <Icon name="circle-alert" :size="16" stroke="var(--err)" />
            <div>
              <div class="title">{{ t('common.error_title') }}</div>
              <div class="body">{{ createGroupError.message }}</div>
            </div>
          </div>
        </div>
        <div class="modal-form-footer">
          <button type="button" class="btn btn-secondary" @click="createGroupModalOpen = false">{{ t('app.cancel') }}</button>
          <button type="submit" class="btn btn-primary" :disabled="submitCreateGroup.busy.value">{{ t('users.create_group_submit') }}</button>
        </div>
      </form>
    </div>
  </div>
</template>
