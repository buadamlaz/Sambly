<script setup>
// Shown while smbd or nmbd still runs with older smb.conf values: a few of
// them are read only when the service starts (internal/samba/restart.go).
import { computed } from 'vue'
import { api } from '../api'
import { useI18n } from '../i18n'
import { useToast } from '../toast'
import { useConfirm } from '../confirm'
import { sambaStatus, refreshSambaStatus } from '../samba'

const { t } = useI18n()
const { show: toast } = useToast()
const { show: confirmShow } = useConfirm()

const services = computed(() => sambaStatus.restart_needed || [])
const names = computed(() => services.value.join(', '))

function restart() {
  const list = [...services.value]
  confirmShow({
    title: t('dashboard.confirm_restart_title', { service: list.join(', ') }),
    body: t('settings.svc_confirm_body'),
    detail: list.map((s) => `systemctl restart ${s}`).join('\n'),
    actionLabel: t('settings.svc_action_restart'),
    color: 'var(--err)', soft: 'var(--err-soft)', icon: 'rotate-cw',
    dangerous: true,
    onConfirm: async () => {
      try {
        for (const s of list) await api.post(`/api/v1/samba/services/${s}/restart`)
        toast(t('settings.restart_done_toast'), list.join(', '), 'ok')
      } catch (err) {
        toast(t('common.error_title'), err.message, 'err')
      }
      refreshSambaStatus().catch(() => {})
    },
  })
}
</script>

<template>
  <div v-if="services.length" class="dash-warn">
    <Icon name="triangle-alert" :size="18" stroke="var(--warn)" />
    <div class="dash-warn-body">
      <div class="dash-warn-title">{{ t('settings.restart_title', { service: names }) }}</div>
      <div class="dash-warn-text">{{ t('settings.restart_body') }}</div>
    </div>
    <button type="button" class="dash-warn-btn" @click="restart">{{ t('settings.svc_action_restart') }}</button>
  </div>
</template>
