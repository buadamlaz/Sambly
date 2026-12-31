<script setup>
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { useI18n, LANGS } from '../i18n'
import { useTheme } from '../theme'
import { useToast } from '../toast'

// Rendered both as the floating pre-auth widget (login/setup) and inside
// the shell header -- one component, so the two instances can never
// drift out of sync with each other or with the underlying state.
const { t, locale, setLocale } = useI18n()
const { mode, setMode } = useTheme()
const { show: toast } = useToast()

const currentLang = computed(() => LANGS.find((l) => l.id === locale.value) || LANGS[0])

const langMenuOpen = ref(false)
function toggleLangMenu() {
  langMenuOpen.value = !langMenuOpen.value
}
function pickLang(id) {
  langMenuOpen.value = false
  if (id !== locale.value) setLocale(id).catch((e) => toast(t('common.error_title'), e.message, 'err'))
}
function onOutsideClick(e) {
  if (langMenuOpen.value && !e.target.closest('.locale-switch')) langMenuOpen.value = false
}
function onEscape(e) {
  if (e.key === 'Escape') langMenuOpen.value = false
}
onMounted(() => {
  document.addEventListener('click', onOutsideClick)
  document.addEventListener('keydown', onEscape)
})
onUnmounted(() => {
  document.removeEventListener('click', onOutsideClick)
  document.removeEventListener('keydown', onEscape)
})
</script>

<template>
  <div class="locale-switch">
    <button type="button" class="locale-switch-trigger" :class="{ open: langMenuOpen }" :title="t('settings.language_label')" @click.stop="toggleLangMenu">
      <Icon name="globe" :size="16" />
      <span class="locale-switch-code">{{ currentLang.code }}</span>
      <Icon name="chevron-down" :size="12" class="locale-switch-caret" />
    </button>
    <div v-if="langMenuOpen" class="locale-switch-menu">
      <button
        type="button"
        v-for="l in LANGS" :key="l.id"
        class="locale-switch-item" :class="{ active: l.id === locale }"
        @click="pickLang(l.id)"
      >
        <span class="locale-switch-item-label">{{ l.label }}</span>
        <span class="locale-switch-item-code">{{ l.code }}</span>
        <Icon name="check" :size="12" bold v-if="l.id === locale" stroke="var(--brand)" />
      </button>
    </div>
  </div>
  <div class="chip-group theme-switch">
    <button type="button" :class="{ active: mode === 'light' }" :aria-pressed="mode === 'light'" :title="t('app.theme_light')" @click="setMode('light')">
      <Icon name="sun" :size="16" />
    </button>
    <button type="button" :class="{ active: mode === 'dark' }" :aria-pressed="mode === 'dark'" :title="t('app.theme_dark')" @click="setMode('dark')">
      <Icon name="moon" :size="16" />
    </button>
    <button type="button" :class="{ active: mode === 'system' }" :aria-pressed="mode === 'system'" :title="t('app.theme_system')" @click="setMode('system')">
      <Icon name="monitor" :size="16" />
    </button>
  </div>
</template>
