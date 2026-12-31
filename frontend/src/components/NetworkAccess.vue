<script setup>
// Settings > Security's "Network access" card: smb.conf's "interfaces" with
// "bind interfaces only" as one choice, and "hosts allow". `save` writes a
// partial [global] update and resolves to whether it worked.
import { ref, computed } from 'vue'
import { useI18n } from '../i18n'
import { useToast } from '../toast'

const props = defineProps({
  conf: { type: Object, required: true },
  save: { type: Function, required: true },
})
const { t } = useI18n()
const { show: toast } = useToast()

const split = (v) => (v || '').split(/[\s,;]+/).filter(Boolean)

// ---- interfaces ----
const interfaces = computed(() => props.conf.available_interfaces || [])
const entries = computed(() => split(props.conf.interfaces))
// The list restricts nothing unless smbd is bound to it, and the other way
// round: anything less than both means every interface.
const picking = computed(() => entries.value.length > 0 && !!props.conf.bind_interfaces_only)
const KINDS = {
  lan: { badge: 'LAN', own: true }, vpn: { badge: 'VPN', own: true }, loopback: { badge: 'LO', own: true }, docker: { badge: 'DKR', own: false },
}
function badgeStyle(kind) {
  return KINDS[kind].own ? { background: 'var(--brand-soft)', color: 'var(--brand-text)' } : { background: 'var(--surface3)', color: 'var(--ram)' }
}
const rows = computed(() => interfaces.value.filter((n) => n.kind !== 'docker').sort((a, b) => (a.kind === 'loopback') - (b.kind === 'loopback')))
const docker = computed(() => interfaces.value.filter((n) => n.kind === 'docker'))
const dockerOpen = ref(false)
const shownRows = computed(() => ({ main: rows.value, docker: dockerOpen.value ? docker.value : [] }))
const dockerOn = computed(() => docker.value.filter((n) => n.matched_by.length).length)
// Entries that select no interface right now, such as a VPN that is down.
const absent = computed(() => entries.value.filter((e) => !interfaces.value.some((n) => n.matched_by.includes(e))))

function rowSub(n) {
  const by = n.matched_by.filter((e) => e.toLowerCase() !== n.name.toLowerCase())
  return [t('settings.net_kind_' + n.kind), ...by].join(' · ')
}
function saveEntries(list) {
  return props.save({ interfaces: list.join(' '), bind_interfaces_only: list.length > 0 }, 'settings.net_interfaces_label')
}
function pickAll() {
  if (picking.value) saveEntries([])
}
function pickSome() {
  if (picking.value) return
  // Starts with everything but Docker's networks, so nobody is cut off.
  saveEntries(entries.value.length ? entries.value : rows.value.map((n) => n.name))
}
function removeEntries(gone) {
  // One entry can select several interfaces ("eth*", a network): the others
  // stay on, by name.
  return entries.value.filter((e) => !gone.includes(e))
}
function saveOrKeepOne(list) {
  // An empty list would open every interface again.
  if (!list.length) toast(t('settings.net_keep_one_title'), t('settings.net_keep_one_body'), 'warn')
  else saveEntries(list)
}
function toggle(n) {
  if (!n.matched_by.length) return saveEntries([...entries.value, n.name])
  const kept = removeEntries(n.matched_by)
  const others = interfaces.value.filter((o) => o !== n && o.matched_by.length && !o.matched_by.some((e) => kept.includes(e)))
  saveOrKeepOne([...kept, ...others.map((o) => o.name)])
}
const newInterface = ref('')
async function addInterface() {
  const add = split(newInterface.value).filter((e) => !entries.value.includes(e))
  if (!add.length || await saveEntries([...entries.value, ...add])) newInterface.value = ''
}

// ---- hosts allow ----
// "A B EXCEPT C": what follows EXCEPT is one entry, and stays last.
const hosts = computed(() => {
  const all = split(props.conf.hosts_allow)
  const i = all.findIndex((e) => e.toUpperCase() === 'EXCEPT')
  return i < 0 ? all : [...all.slice(0, i), all.slice(i).join(' ')]
})
const isExcept = (e) => /^except /i.test(e)
const listOpened = ref(false)
const listing = computed(() => hosts.value.length > 0 || listOpened.value)
function saveHosts(list) {
  if (list.every(isExcept)) list = []
  list = [...list.filter((e) => !isExcept(e)), ...list.filter(isExcept)]
  return props.save({ hosts_allow: list.join(' ') }, 'settings.net_hostsallow_label')
}
async function allowEveryone() {
  if (!hosts.value.length || await saveHosts([])) listOpened.value = false
}
async function removeHost(h) {
  listOpened.value = true // stays open on the last one
  await saveHosts(hosts.value.filter((e) => e !== h))
}
const newHost = ref('')
async function addHost() {
  const add = split(newHost.value).filter((e) => !hosts.value.includes(e))
  if (!add.length || await saveHosts([...hosts.value, ...add])) newHost.value = ''
}
const ownNetwork = computed(() => (interfaces.value.find((n) => n.kind === 'lan' && n.network) || {}).network || '')
</script>

<template>
  <div class="card">
    <div class="settings-group-head">
      <div class="settings-group-title">{{ t('settings.net_group_title') }}</div>
    </div>
    <div class="settings-group-body">
      <div class="settings-block">
        <div class="settings-item-row">
          <div style="flex:1;min-width:0">
            <div class="settings-item-label">{{ t('settings.net_interfaces_label') }}</div>
            <div class="settings-item-body">{{ t('settings.net_interfaces_body') }}</div>
          </div>
          <div class="settings-viewpick">
            <button type="button" class="settings-viewpick-btn" :class="{ active: !picking }" :aria-pressed="!picking" @click="pickAll">{{ t('settings.net_interfaces_all') }}</button>
            <button type="button" class="settings-viewpick-btn" :class="{ active: picking }" :aria-pressed="picking" @click="pickSome">{{ t('settings.net_interfaces_some') }}</button>
          </div>
        </div>
        <template v-if="picking">
          <div class="wizard-access-list">
            <template v-for="(list, part) in shownRows" :key="part">
              <div v-if="part === 'docker' && docker.length" class="wizard-access-row">
                <div class="wizard-access-badge" :style="badgeStyle('docker')">{{ KINDS.docker.badge }}</div>
                <div class="ug-row-body">
                  <div class="settings-item-label">{{ t('settings.net_docker_label') }}</div>
                  <div class="ug-row-sub">{{ t('settings.net_docker_sub', { count: docker.length, on: dockerOn }) }}</div>
                </div>
                <button type="button" class="settings-action-btn" :aria-expanded="dockerOpen" @click="dockerOpen = !dockerOpen">{{ t(dockerOpen ? 'settings.net_docker_hide' : 'settings.net_docker_show') }}</button>
              </div>
              <div v-for="n in list" :key="n.name" class="wizard-access-row">
                <div class="wizard-access-badge" :style="badgeStyle(n.kind)">{{ KINDS[n.kind].badge }}</div>
                <div class="ug-row-body">
                  <div class="ug-row-name">{{ n.name }}</div>
                  <div class="ug-row-sub">{{ rowSub(n) }}</div>
                </div>
                <span class="settings-net-addr" :title="n.addresses.join(', ')">{{ n.addresses[0] }}</span>
                <button type="button" class="settings-toggle" :class="{ on: n.matched_by.length }" :aria-pressed="n.matched_by.length > 0" :aria-label="n.name" @click="toggle(n)">
                  <span class="settings-toggle-knob"></span>
                </button>
              </div>
            </template>
            <div v-for="e in absent" :key="e" class="wizard-access-row">
              <div class="wizard-access-badge" style="background:var(--surface3);color:var(--text3)">—</div>
              <div class="ug-row-body">
                <div class="ug-row-name">{{ e }}</div>
                <div class="ug-row-sub">{{ t('settings.net_absent') }}</div>
              </div>
              <button type="button" class="wizard-access-remove" :aria-label="t('settings.net_remove', { value: e })" @click="saveOrKeepOne(removeEntries([e]))">
                <Icon name="x" :size="14" />
              </button>
            </div>
          </div>
          <div class="ug-add-row">
            <div class="ug-suggest-wrap">
              <input v-model="newInterface" type="text" autocomplete="off" spellcheck="false" :aria-label="t('settings.net_interfaces_label')" :placeholder="t('settings.net_interfaces_placeholder')" @keydown.enter="addInterface">
            </div>
            <button type="button" @click="addInterface">{{ t('settings.net_add') }}</button>
          </div>
        </template>
      </div>

      <div class="settings-block">
        <div class="settings-item-row">
          <div style="flex:1;min-width:0">
            <div class="settings-item-label">{{ t('settings.net_hostsallow_label') }}</div>
            <div class="settings-item-body">{{ t('settings.net_hostsallow_body') }}</div>
          </div>
          <div class="settings-viewpick">
            <button type="button" class="settings-viewpick-btn" :class="{ active: !listing }" :aria-pressed="!listing" @click="allowEveryone">{{ t('settings.net_hostsallow_all') }}</button>
            <button type="button" class="settings-viewpick-btn" :class="{ active: listing }" :aria-pressed="listing" @click="listOpened = true">{{ t('settings.net_hostsallow_some') }}</button>
          </div>
        </div>
        <template v-if="listing">
          <div class="ug-chip-row">
            <span v-if="!hosts.length" class="settings-item-body" style="margin:0">{{ t('settings.net_hostsallow_empty') }}</span>
            <span v-for="h in hosts" :key="h" class="ug-chip ug-chip-brand">
              {{ h }}
              <button type="button" class="ug-chip-remove" :aria-label="t('settings.net_remove', { value: h })" @click="removeHost(h)">×</button>
            </span>
          </div>
          <div class="ug-add-row">
            <div class="ug-suggest-wrap">
              <input v-model="newHost" type="text" autocomplete="off" spellcheck="false" :aria-label="t('settings.net_hostsallow_label')" :placeholder="t('settings.net_hostsallow_placeholder')" @keydown.enter="addHost">
            </div>
            <button type="button" @click="addHost">{{ t('settings.net_add') }}</button>
            <button v-if="ownNetwork && !hosts.includes(ownNetwork)" type="button" :title="ownNetwork" @click="saveHosts([...hosts, ownNetwork])">{{ t('settings.net_add_own') }}</button>
          </div>
        </template>
      </div>
    </div>
  </div>
</template>
