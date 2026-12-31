<script setup>
import { useToast } from '../toast'
import { useI18n } from '../i18n'

const { toasts, remove } = useToast()
const { t: tr } = useI18n()

const colors = { ok: 'var(--ok)', warn: 'var(--warn)', err: 'var(--err)', info: 'var(--info)' }
</script>

<template>
  <div class="toast-stack" role="status">
    <div v-for="t in toasts" :key="t.id" class="toast" :style="{ borderColor: colors[t.kind] || colors.ok }">
      <div class="toast-dot" :style="{ background: colors[t.kind] || colors.ok }"></div>
      <div style="flex:1;min-width:0">
        <div class="toast-title">{{ t.title }}</div>
        <div v-if="t.body" class="toast-body">{{ t.body }}</div>
      </div>
      <button type="button" class="toast-close" :aria-label="tr('common.close')" @click="remove(t.id)">
        <Icon name="x" :size="14" />
      </button>
    </div>
  </div>
</template>
