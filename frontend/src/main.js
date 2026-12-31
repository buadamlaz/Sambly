import { createApp } from 'vue'
import { router } from './router'
import './styles/fonts.css'
import './styles/tokens.css'
import './styles/app.css'
import './styles/shell.css'
import './styles/controls.css'
import App from './App.vue'
import Icon from './components/Icon.vue'
import { vModal } from './modal'

const app = createApp(App)
app.use(router)
app.component('Icon', Icon)
app.directive('modal', vModal)

router.isReady().then(() => {
  app.mount('#app')
})
