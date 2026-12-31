<script setup>
// The one way to draw an icon. Sizes are even numbers, so that an icon sits
// on whole pixels in the middle of a button; the line is about 1.5 px wide at
// every size. Color: the text's, or a stroke attribute.
import { computed } from 'vue'
import ICONS from '../icons'

const props = defineProps({
  name: { type: String, required: true },
  size: { type: Number, default: 16 },
  bold: { type: Boolean, default: false },
})
const width = computed(() => ((props.bold ? 2 : props.size >= 18 ? 1.65 : 1.5) * 24) / props.size)
</script>

<template>
  <svg class="icon" :width="size" :height="size" viewBox="0 0 24 24" fill="none" stroke="currentColor" :stroke-width="width" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" v-html="ICONS[name]"></svg>
</template>
