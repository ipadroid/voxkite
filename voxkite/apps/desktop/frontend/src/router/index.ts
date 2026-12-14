import { createRouter, createWebHashHistory } from 'vue-router'
import HomePage from '@/pages/HomePage.vue'
import AsrPage from '@/pages/AsrPage.vue'
import TtsPage from '@/pages/TtsPage.vue'
import TextPage from '@/pages/TextPage.vue'
import DictationPage from '@/pages/DictationPage.vue'
import ModelsPage from '@/pages/ModelsPage.vue'
import SettingsPage from '@/pages/SettingsPage.vue'
import DeveloperPage from '@/pages/DeveloperPage.vue'

export const routes = [
  { path: '/', name: 'home', component: HomePage },
  { path: '/asr', name: 'asr', component: AsrPage },
  { path: '/tts', name: 'tts', component: TtsPage },
  { path: '/text', name: 'text', component: TextPage },
  { path: '/dictation', name: 'dictation', component: DictationPage },
  { path: '/models', name: 'models', component: ModelsPage },
  { path: '/settings', name: 'settings', component: SettingsPage },
  { path: '/developer', name: 'developer', component: DeveloperPage }
]

export function createDesktopRouter() {
  return createRouter({
    history: createWebHashHistory(),
    routes
  })
}
