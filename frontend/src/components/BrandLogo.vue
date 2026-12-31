<script setup>
// The Sambly logo at its UI sizes: "icon", "word" (sidebar) and "logo"
// (the login screen's always-dark panel).
//
// Deliberately pre-rendered PNGs, not inline SVG: Chrome on a GPU with 4x
// multisampling draws small vector paths with only 5 edge tones, which
// looked visibly jagged on a real 100%-scaled monitor. An image is drawn
// as is. Every common display scale has its own file, so nothing is
// upscaled. The colors are the brand's own and do not follow the user's
// personal accent.
import { computed } from 'vue'

const props = defineProps({ variant: { type: String, default: 'logo' } })

const SIZES = { icon: [35, 36], word: [86, 23], logo: [190, 50] }
const size = computed(() => SIZES[props.variant])
const themes = computed(() => (props.variant === 'logo' ? ['dark'] : ['light', 'dark']))

const file = (theme, scale) => `/logo/${props.variant}-${theme}-${scale}.png`
const srcset = (theme) => ['1x', '1.25x', '1.5x', '2x', '3x'].map((s) => `${file(theme, s)} ${s}`).join(', ')
</script>

<template>
  <span class="brand-logo" :class="{ themed: themes.length > 1 }">
    <img
      v-for="th in themes" :key="th" :class="'on-' + th"
      :src="file(th, '1x')" :srcset="srcset(th)" :width="size[0]" :height="size[1]" alt="Sambly" draggable="false"
    >
  </span>
</template>
