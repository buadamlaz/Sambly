// App-wide auth/session state. 'view' gates which of Login / Setup / the
// authenticated shell App.vue renders.
import { reactive } from 'vue'

export const auth = reactive({
  view: 'loading', // 'loading' | 'login' | 'setup' | 'app'
  // The session ended while something was unsaved: the app stays, with the
  // login form on top.
  relogin: false,
  setupCode: false, // first-run setup asks for the code from the server's log
  username: '',
  role: '',
  locale: 'en',
})
