<script setup>
import { ref, watch, nextTick, onMounted, onBeforeUnmount } from 'vue'
import { useContextMenu } from '../contextmenu'

const { state, hide } = useContextMenu()
const menuEl = ref(null)

// Any click (or a new right-click)
// anywhere outside the menu closes it -- capture phase so it always wins
// over a target's own stopPropagation.
function onDocClick(e) {
  if (state.visible && menuEl.value && !menuEl.value.contains(e.target)) hide()
}
// Keyboard: arrows move, Enter runs, Escape closes. Capture phase, so the
// screen behind doesn't react as well.
const focused = ref(-1)
function onKeydown(e) {
  if (!state.visible) return
  const step = { ArrowDown: 1, ArrowUp: -1 }[e.key]
  if (e.key === 'Escape' || e.key === 'Tab') hide()
  else if (step) {
    let i = focused.value
    do { i = (i + step + state.items.length) % state.items.length } while (state.items[i].sep)
    focused.value = i
  } else if (e.key === 'Enter' && state.items[focused.value]) run(state.items[focused.value])
  e.preventDefault()
  e.stopPropagation()
}

// Placed where asked, then moved so that all of it is on screen.
const pos = ref({ left: '0px', top: '0px' })
watch(() => [state.visible, state.x, state.y, state.items], async () => {
  if (!state.visible) return
  focused.value = -1
  pos.value = { left: state.x + 'px', top: state.y + 'px' }
  await nextTick()
  if (!menuEl.value) return
  const { offsetWidth, offsetHeight } = menuEl.value
  const fit = (at, size, room) => Math.max(8, Math.min(at, room - size - 8)) + 'px'
  pos.value = { left: fit(state.x, offsetWidth, window.innerWidth), top: fit(state.y, offsetHeight, window.innerHeight) }
})

onMounted(() => {
  window.addEventListener('keydown', onKeydown, true)
  document.addEventListener('click', onDocClick, true)
  document.addEventListener('contextmenu', onDocClick, true)
})
onBeforeUnmount(() => {
  window.removeEventListener('keydown', onKeydown, true)
  document.removeEventListener('click', onDocClick, true)
  document.removeEventListener('contextmenu', onDocClick, true)
})

function run(item) {
  hide()
  item.run()
}
</script>

<template>
  <div v-if="state.visible" ref="menuEl" class="ctx-menu" role="menu" :style="pos">
    <div v-if="state.title" class="ctx-menu-head">
      <div class="ctx-menu-title">{{ state.title }}</div>
    </div>
    <template v-for="(it, idx) in state.items" :key="idx">
      <div v-if="it.sep" class="ctx-menu-sep"></div>
      <div v-else class="ctx-menu-item" :class="{ focused: idx === focused }" role="menuitem" :style="{ color: it.danger ? 'var(--err-text)' : 'inherit' }" @click="run(it)">
        <span class="ctx-menu-label">{{ it.label }}</span>
        <span v-if="it.key" class="ctx-menu-key">{{ it.key }}</span>
      </div>
    </template>
  </div>
</template>
