<script setup>
import { ref } from 'vue'
import { useConfirm } from '../confirm'
import { useI18n } from '../i18n'

const { state, cancel, confirmAction } = useConfirm()
const { t } = useI18n()

// The second click of a double click must not hit what is underneath.
const closing = ref(false)
function shield(e) {
  if (!e.detail) return // the keyboard
  closing.value = true
  setTimeout(() => { closing.value = false }, 300)
}

// White text needs a darker shade than the icon's color.
const FILL = { 'var(--err)': 'var(--err-fill)', 'var(--warn)': 'var(--warn-fill)' }
</script>

<template>
  <div v-if="closing" style="position:fixed;inset:0;z-index:1000"></div>
  <div v-if="state.visible" class="modal-overlay" v-modal="cancel">
    <div class="modal-card">
      <div class="modal-icon-row">
        <div class="modal-icon" :style="{ background: state.soft, color: state.color }">
          <Icon :name="state.icon" :size="20" />
        </div>
        <div class="modal-body">
          <div class="modal-title">{{ state.title }}</div>
          <div class="modal-text">{{ state.body }}</div>
          <pre v-if="state.detail" class="modal-detail">{{ state.detail }}</pre>
          <div v-if="state.impact" class="modal-impact">{{ state.impact }}</div>
        </div>
      </div>
      <div class="modal-actions">
        <button type="button" class="btn btn-secondary" :data-autofocus="state.color === 'var(--err)' ? '' : null" @click="cancel">{{ t('app.cancel') }}</button>
        <button type="button" class="btn modal-confirm-btn" :data-autofocus="state.color === 'var(--err)' ? null : ''" :style="{ background: FILL[state.color] || 'var(--brand-fill)', color: '#fff' }" @click="shield($event); confirmAction()">{{ state.actionLabel }}</button>
      </div>
    </div>
  </div>
</template>
