import { localDictation } from "./localDictation"
import { createApp } from 'vue'
import { createPinia } from 'pinia'
import App from './App.vue'
import { createDesktopRouter } from './router'
import { createDesktopI18n } from './locales'
import './styles/main.css'
import { useAppearance } from './composables/useAppearance'

useAppearance()

const app = createApp(App)
app.use(createPinia())
app.use(createDesktopRouter())
app.use(createDesktopI18n('zh-CN'))
app.mount('#app')
Object.defineProperty(window, 'voxkiteLocalDictation', { value: localDictation })
