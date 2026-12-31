<script setup>
// Shown while Sambly's settings file differs from what it started with, or
// is one that it would not start with.
import { onMounted, onUnmounted } from 'vue'
import { useI18n } from '../i18n'
import { self, refreshSelf, useSelfRestart } from '../self'

const { t } = useI18n()
const restart = useSelfRestart()

// Whoever edits the file comes back to this tab afterwards.
const look = () => { if (!document.hidden && !self.restarting) refreshSelf().catch(() => {}) }
onMounted(() => {
  look()
  document.addEventListener('visibilitychange', look)
  window.addEventListener('focus', look)
})
onUnmounted(() => {
  document.removeEventListener('visibilitychange', look)
  window.removeEventListener('focus', look)
})
</script>

<template>
  <div v-if="self.config_error" class="dash-warn dash-warn-err">
    <Icon name="triangle-alert" :size="18" stroke="var(--err)" />
    <div class="dash-warn-body">
      <div class="dash-warn-title">{{ t('settings.self_error_title') }}</div>
      <div class="dash-warn-code">{{ self.config_error }}</div>
      <div class="dash-warn-text">{{ t('settings.self_error_body') }}</div>
    </div>
  </div>
  <div v-else-if="self.changed.length" class="dash-warn">
    <Icon name="triangle-alert" :size="18" stroke="var(--warn)" />
    <div class="dash-warn-body">
      <div class="dash-warn-title">{{ t('settings.self_changed_title') }}</div>
      <div class="dash-warn-code">{{ self.changed.join(', ') }}</div>
      <div class="dash-warn-text">{{ t('settings.self_changed_body') }}</div>
    </div>
    <button type="button" class="dash-warn-btn" :disabled="self.restarting" @click="restart">{{ t(self.restarting ? 'settings.self_restarting' : 'settings.svc_action_restart') }}</button>
  </div>
</template>
