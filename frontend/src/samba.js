// Shared Samba status (service health, server facts) so the sidebar's
// mini health widget and the Dashboard's full card stay in sync without
// fetching independently and drifting.
import { reactive } from 'vue'
import { api } from './api'

export const sambaStatus = reactive({
  loaded: false,
  installed: false,
  version: '', // Samba's
  sambly_version: '',
  config_path: '',
  allowed_dirs: [],
  services: {},
  server: {},
})

// smb.conf says "disable netbios = yes": nmbd is off on purpose, not down.
export function nmbdOff() {
  return sambaStatus.netbios === false && sambaStatus.services.nmbd !== 'running'
}

// state is the API's word for a service's state.
export function serviceStateLabel(state, t) {
  return state ? t('common.state_' + state) : '—'
}

export async function refreshSambaStatus() {
  const data = await api.get('/api/v1/samba/status')
  Object.assign(sambaStatus, data, { loaded: true })
  return data
}
