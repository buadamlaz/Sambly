// Sambly's own service: its settings file and starting it again. Shared by
// the dashboard, the settings page and the notice on both.
import { reactive } from 'vue'
import { api } from './api'
import { useI18n } from './i18n'
import { useToast } from './toast'
import { useConfirm } from './confirm'

export const self = reactive({ config_path: '', changed: [], config_error: '', started_at: '', restarting: false })

export async function refreshSelf() {
  Object.assign(self, await api.get('/api/v1/sambly'))
}

export function useSelfRestart() {
  const { t } = useI18n()
  const { show: toast } = useToast()
  const { show: confirmShow } = useConfirm()

  // Gone for a moment, then back with another start time.
  async function wait(before) {
    const until = Date.now() + 40000
    while (Date.now() < until) {
      await new Promise((ok) => setTimeout(ok, 700))
      try {
        if ((await api.get('/api/v1/sambly')).started_at !== before) { location.reload(); return }
      } catch (e) { /* restarting */ }
    }
    self.restarting = false
    toast(t('common.error_title'), t('settings.self_no_answer'), 'err')
  }

  return () => confirmShow({
    title: t('settings.self_restart_title'),
    body: t('settings.self_restart_body'),
    detail: 'systemctl restart sambly',
    actionLabel: t('settings.svc_action_restart'),
    icon: 'rotate-cw',
    onConfirm: async () => {
      if (self.restarting) return
      const before = self.started_at
      self.restarting = true
      try {
        await api.post('/api/v1/sambly/restart')
      } catch (err) {
        self.restarting = false
        toast(t('common.error_title'), err.message, 'err')
        refreshSelf().catch(() => {})
        return
      }
      wait(before)
    },
  })
}
