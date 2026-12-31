<script setup>
import { ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api'
import { useI18n } from '../i18n'
import { auth } from '../auth'
import ThemeLocaleSwitch from '../components/ThemeLocaleSwitch.vue'
import BrandLogo from '../components/BrandLogo.vue'
import PasswordField from '../components/PasswordField.vue'

const { t, locale } = useI18n()
const router = useRouter()

const username = ref('')
const password = ref('')
const busy = ref(false)
const remember = ref(true)
const error = ref(null) // { message }
watch(locale, () => { error.value = null }) // its text is in the old language

async function submit() {
  error.value = null
  busy.value = true
  try {
    const user = await api.post('/api/v1/auth/login', { username: username.value.trim(), password: password.value, remember: remember.value })
    password.value = ''
    if (auth.relogin) {
      // Same person: carry on where the session ended.
      if (user.username === auth.username) auth.relogin = false
      else window.location.reload()
      return
    }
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
  <div class="login-grid">
    <aside class="login-aside">
      <div class="brand-row">
        <BrandLogo class="login-logo" />
        <!-- Part of the brand, like the name: the same in every language. -->
        <div class="brand-slogan" lang="en">Samba, made simple</div>
      </div>
      <div class="login-pitch">
        <div class="eyebrow">{{ t('auth.login_subtitle') }}</div>
        <div class="headline">{{ t('auth.login_intro') }}</div>
        <div class="login-points">
          <div class="point">
            <Icon name="shield-check" :size="18" stroke="#34D399" />
            <p>{{ t('auth.no_shell_access') }}</p>
          </div>
          <div class="point">
            <Icon name="lock" :size="18" stroke="#60A5FA" />
            <p>{{ t('auth.session_policy_note') }}</p>
          </div>
          <div class="point">
            <Icon name="folder-lock" :size="18" stroke="#FBBF24" />
            <p>{{ t('auth.filesystem_policy_note') }}</p>
          </div>
        </div>
      </div>
      <div></div>
    </aside>

    <div class="login-main">
      <form class="login-card" novalidate @submit.prevent="submit">
        <h1>{{ t('auth.login_title') }}</h1>
        <div v-if="auth.relogin" class="subtitle">{{ t('auth.relogin_subtitle') }}</div>

        <div v-if="error" class="form-error" role="alert">
          <Icon name="circle-alert" :size="16" stroke="var(--err)" />
          <div>
            <div class="title">{{ t('common.error_title') }}</div>
            <div class="body">{{ error.message }}</div>
          </div>
        </div>

        <div class="field-group">
          <label class="field">
            <span>{{ t('auth.username_label') }}</span>
            <input v-model="username" type="text" autocomplete="username" spellcheck="false" required>
          </label>
          <label class="field">
            <span>{{ t('auth.password_label') }}</span>
            <PasswordField v-model="password" autocomplete="current-password" :minlength="1" />
          </label>
          <label class="remember-row">
            <input v-model="remember" type="checkbox">
            <span>{{ t('auth.remember_session') }}</span>
          </label>
          <button type="submit" class="btn btn-primary" :disabled="busy">
            <Icon name="loader-circle" :size="16" v-if="busy" class="spin" />
            <span>{{ t('auth.sign_in') }}</span>
          </button>
        </div>
      </form>
    </div>
  </div>
</template>
