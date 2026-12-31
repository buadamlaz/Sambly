<script setup>
import { ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api'
import { useI18n, LANGS } from '../i18n'
import { auth } from '../auth'
import ThemeLocaleSwitch from '../components/ThemeLocaleSwitch.vue'
import BrandLogo from '../components/BrandLogo.vue'
import PasswordField from '../components/PasswordField.vue'

const { t, locale, setLocale } = useI18n()
const router = useRouter()

const setupUsername = ref('')
// Asked for when the page isn't opened on the server itself.
const code = ref('')
const setupLocale = ref(locale.value)
const password = ref('')
const passwordConfirm = ref('')
const busy = ref(false)
const error = ref(null)

// The "Language" field drives the page's displayed language too, not
// just the value saved for the new admin -- and stays in sync when the
// page locale changes via the corner switcher instead.
watch(locale, (l) => { setupLocale.value = l })
function onLocaleSelect() {
  setLocale(setupLocale.value)
}

async function submit() {
  error.value = null
  if (password.value !== passwordConfirm.value) {
    error.value = { message: t('auth.error_password_mismatch') }
    return
  }
  busy.value = true
  try {
    const user = await api.post('/api/v1/setup/admin', {
      username: setupUsername.value.trim(),
      password: password.value,
      locale: setupLocale.value,
      code: code.value.trim(),
    })
    auth.username = user.username
    auth.role = user.role
    auth.locale = user.locale
    auth.view = 'app'
    router.push({ name: 'dashboard' })
  } catch (err) {
    error.value = err
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="top-controls">
    <ThemeLocaleSwitch />
  </div>
  <div class="setup-wrap">
    <div class="setup-inner">
      <div class="setup-head">
        <BrandLogo variant="icon" class="setup-logo-icon" />
        <div class="title">{{ t('auth.setup_title') }}</div>
      </div>

      <form class="card" novalidate @submit.prevent="submit">
        <div class="card-head">
          <div class="title">{{ t('auth.setup_admin_step') }}</div>
          <div class="subtitle">{{ t('auth.setup_admin_subtitle') }}</div>
        </div>

        <div class="card-body">
          <div class="callout callout-warn">
            <Icon name="triangle-alert" :size="16" />
            <p>{{ t('auth.setup_admin_warning') }}</p>
          </div>

          <div v-if="error" class="form-error" role="alert">
            <Icon name="circle-alert" :size="16" stroke="var(--err)" />
            <div>
              <div class="title">{{ t('common.error_title') }}</div>
              <div class="body">{{ error.message }}</div>
            </div>
          </div>

          <label v-if="auth.setupCode" class="field plain">
            <span>{{ t('auth.setup_code_label') }}</span>
            <input v-model="code" type="text" autocomplete="off" spellcheck="false" placeholder="XXXX-XXXX-XXXX-XXXX" required>
            <small>{{ t('auth.setup_code_hint') }}</small>
          </label>
          <div class="grid-2">
            <label class="field plain">
              <span>{{ t('auth.username_label') }}</span>
              <input v-model="setupUsername" type="text" autocomplete="username" spellcheck="false" required minlength="3" maxlength="64">
            </label>
            <label class="field plain">
              <span>{{ t('auth.locale_label') }}</span>
              <select v-model="setupLocale" @change="onLocaleSelect">
                <option v-for="l in LANGS" :key="l.id" :value="l.id">{{ l.label }}</option>
              </select>
            </label>
          </div>
          <label class="field">
            <span>{{ t('auth.password_label') }}</span>
            <PasswordField v-model="password" />
          </label>
          <label class="field">
            <span>{{ t('auth.confirm_password_label') }}</span>
            <PasswordField v-model="passwordConfirm" />
          </label>
        </div>

        <div class="card-foot">
          <div style="flex:1"></div>
          <button type="submit" class="btn btn-primary" :disabled="busy">
            <Icon name="loader-circle" :size="16" v-if="busy" class="spin" />
            <span>{{ t('auth.finish_setup') }}</span>
          </button>
        </div>
      </form>
    </div>
  </div>
</template>
