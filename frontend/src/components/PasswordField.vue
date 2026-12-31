<script setup>
import { ref } from 'vue'
import { useI18n } from '../i18n'
import { MIN_PASSWORD } from '../password'

defineProps({
  modelValue: { type: String, default: '' },
  autocomplete: { type: String, default: 'new-password' },
  minlength: { type: [String, Number], default: MIN_PASSWORD },
})
defineEmits(['update:modelValue'])

const { t } = useI18n()
const visible = ref(false)
</script>

<template>
  <span class="password-wrap">
    <input
      :value="modelValue"
      @input="$emit('update:modelValue', $event.target.value)"
      :type="visible ? 'text' : 'password'"
      :autocomplete="autocomplete"
      :minlength="minlength"
      required
    >
    <button type="button" class="password-toggle" @click="visible = !visible">
      {{ visible ? t('auth.hide_password') : t('auth.show_password') }}
    </button>
  </span>
</template>
