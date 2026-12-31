import { createRouter, createWebHistory } from 'vue-router'
import DashboardView from './views/DashboardView.vue'
import UsersView from './views/UsersView.vue'
import SettingsView from './views/SettingsView.vue'
import SharesView from './views/SharesView.vue'
import SmbConfView from './views/SmbConfView.vue'
import FilesView from './views/FilesView.vue'
import AuditView from './views/AuditView.vue'
import SessionsView from './views/SessionsView.vue'
import OpenFilesView from './views/OpenFilesView.vue'
import MonitoringView from './views/MonitoringView.vue'
import LogsView from './views/LogsView.vue'
import ProfileView from './views/ProfileView.vue'
import { watch } from 'vue'
import { useI18n } from './i18n'
import { useConfirm } from './confirm'
import { confirmDiscard } from './unsaved'

// One real, bookmarkable route per sidebar item. The Go server's spaHandler
// (internal/httpserver/spa.go) serves index.html for all of these.
export const routes = [
  { path: '/', redirect: '/dashboard' },
  { path: '/dashboard', name: 'dashboard', component: DashboardView, meta: { section: 'nav.group_overview', title: 'nav.dashboard' } },
  // Files & Samba is one merged group -- there is a single sharing screen
  // (Shares).
  { path: '/files', name: 'files', component: FilesView, meta: { section: 'nav.group_files_samba', title: 'nav.files' } },
  { path: '/shares', name: 'shares', component: SharesView, meta: { section: 'nav.group_files_samba', title: 'nav.shares' } },
  { path: '/sessions', name: 'sessions', component: SessionsView, meta: { section: 'nav.group_files_samba', title: 'nav.sessions' } },
  { path: '/openfiles', name: 'openfiles', component: OpenFilesView, meta: { section: 'nav.group_files_samba', title: 'nav.openfiles' } },
  { path: '/users', name: 'users', component: UsersView, meta: { section: 'nav.group_files_samba', title: 'nav.users' } },
  { path: '/smbconf', name: 'smbconf', component: SmbConfView, meta: { section: 'nav.group_configuration', title: 'nav.smbconf' } },
  { path: '/settings', name: 'settings', component: SettingsView, meta: { section: 'nav.group_configuration', title: 'nav.settings' } },
  { path: '/logs', name: 'logs', component: LogsView, meta: { section: 'nav.group_system', title: 'nav.logs' } },
  { path: '/monitoring', name: 'monitoring', component: MonitoringView, meta: { section: 'nav.group_system', title: 'nav.monitoring' } },
  { path: '/audit', name: 'audit', component: AuditView, meta: { section: 'nav.group_system', title: 'nav.audit' } },
  { path: '/profile', name: 'profile', component: ProfileView, meta: { section: 'nav.group_account', title: 'nav.profile' } },
  { path: '/:pathMatch(.*)*', redirect: '/dashboard' },
]

export const router = createRouter({
  history: createWebHistory(),
  routes,
})

router.beforeEach(() => confirmDiscard())

// A question about the screen just left must not stay open over the next one.
router.afterEach(() => {
  useConfirm().drop()
})

// t() gives the key back until the language file is there (every reload).
const { t } = useI18n()
watch(() => {
  const key = router.currentRoute.value.meta.title
  const title = key ? t(key) : ''
  return title && title !== key ? title + ' · Sambly' : 'Sambly'
}, (title) => { document.title = title }, { immediate: true })
