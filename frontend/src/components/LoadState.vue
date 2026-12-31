<script setup>
// What a list shows before its data is there, so that "still loading" and
// "could not load" never look like "there is nothing".
import { useI18n } from '../i18n'

defineProps({ failed: { type: Boolean, default: false } })
defineEmits(['retry'])
const { t } = useI18n()
</script>

<template>
  <div class="load-state" role="status">
    <template v-if="failed">
      <div class="load-state-title">{{ t('common.load_failed_title') }}</div>
      <div class="load-state-body">{{ t('common.load_failed_body') }}</div>
      <button type="button" class="dash-outline-btn" @click="$emit('retry')">{{ t('common.retry') }}</button>
    </template>
    <div v-else class="load-state-body">{{ t('common.loading') }}</div>
  </div>
</template>
