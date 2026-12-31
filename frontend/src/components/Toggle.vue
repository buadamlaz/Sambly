<script setup>
// The one on/off switch. label names it for screen readers; the click event
// passes through to the button.
defineProps({ on: { type: Boolean, default: false }, label: { type: String, required: true } })
</script>

<template>
  <button type="button" class="settings-toggle" :class="{ on }" role="switch" :aria-checked="on" :aria-label="label">
    <span class="settings-toggle-knob"></span>
  </button>
</template>
