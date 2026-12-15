<script setup lang="ts">
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  Home,
  AudioLines,
  Volume2,
  WandSparkles,
  Keyboard,
  Layers,
  Settings,
  SquareTerminal,
  ChevronRight
} from 'lucide-vue-next'
import logoUrl from '@/assets/voxkite_logo.svg'
import { useRuntimeStore } from '@/stores/runtime'
import { useAppUpdate } from '@/services/appUpdate'

const { t, locale } = useI18n()
const route = useRoute()
const router = useRouter()
const runtimeStore = useRuntimeStore()
const { status: update } = useAppUpdate()

const workbenchItems = [
  { path: '/', key: 'home', icon: Home },
  { path: '/dictation', key: 'dictation', icon: Keyboard },
  { path: '/asr', key: 'asr', icon: AudioLines },
  { path: '/tts', key: 'tts', icon: Volume2 },
  { path: '/text', key: 'text', icon: WandSparkles }
]

const managementItems = [
  { path: '/models', key: 'models', icon: Layers },
  { path: '/settings', key: 'settings', icon: Settings },
  { path: '/developer', key: 'developer', icon: SquareTerminal }
]

const dotColor = computed(() => {
  switch (runtimeStore.snapshot.connState) {
    case 'connected':
      return 'bg-[var(--green)]'
    case 'connecting':
    case 'reconnecting':
      return 'bg-[var(--warn)]'
    case 'error':
      return 'bg-[var(--danger)]'
    default:
      return 'bg-[var(--muted)]'
  }
})

const serviceLabel = computed(() => {
  const s = runtimeStore.snapshot.connState
  if (s === 'connected') return t('status.connected')
  return t(`status.${s}`)
})

function navigate(path: string) {
  void router.push(path)
}
</script>

<template>
  <aside class="sidebar" :aria-label="locale === 'en' ? 'Main navigation' : '主导航'">
    <div class="window-drag brand">
      <img :src="logoUrl" alt="" width="41" height="41" />
      <strong>{{ t('app.name') }}</strong>
    </div>
    <nav>
      <ul v-for="(items, i) in [workbenchItems, managementItems]" :key="i">
        <li class="sr-only">{{ t(i === 0 ? 'nav.workbench' : 'nav.management') }}</li>
        <li v-for="item in items" :key="item.path">
          <button type="button" :aria-current="route.path === item.path ? 'page' : undefined" @click="navigate(item.path)">
            <component :is="item.icon" :size="19" :stroke-width="1.8" aria-hidden="true" />
            {{ t('nav.' + item.key) }}
            <span v-if="item.key === 'settings' && update?.notify" data-testid="update-dot"
              class="ml-auto h-2 w-2 rounded-full bg-[var(--accent)]" role="img"
              :aria-label="locale === 'en' ? 'Update available' : '有新版本'" />
          </button>
        </li>
      </ul>
    </nav>
    <button type="button" class="service" data-testid="sidebar-service-btn"
      :aria-label="t('home.serviceManageBtn') + ': ' + serviceLabel" @click="runtimeStore.openServiceDialog()">
      <span class="h-2 w-2 rounded-full shrink-0" :class="dotColor" aria-hidden="true" />
      <span data-testid="sidebar-service-status">{{ serviceLabel }}</span>
      <ChevronRight :size="15" class="ml-auto" aria-hidden="true" />
    </button>
  </aside>
</template>

<style scoped>
.sidebar {
  display:flex; flex-direction:column; flex:none; width:var(--sidebar-width); height:100%;
  background:var(--bg); border-right:1px solid var(--line); padding:0 15px 19px; user-select:none;
}
.brand {
  display:flex; align-items:center; gap:7px; font-size:1.4rem; letter-spacing:-.036em;
  padding:63px 0 32px 7px; font-family:"SF Pro Display",-apple-system,sans-serif;
}
.brand strong { font-weight:675; }
nav { flex:1; min-height:0; overflow-y:auto; padding:3px; margin-inline:-3px; }
ul { display:grid; gap:4px; }
ul + ul::before { content:""; margin:19px 13px 17px; border-top:1px solid var(--line); }
button {
  display:flex; align-items:center; gap:13px; min-height:44px; border-radius:11px;
  padding:7px 15px; width:100%; text-align:left; font-size:.91rem; font-weight:450; line-height:1.3;
}
button svg, .service { color:var(--muted); }
button:hover { background:var(--surface); }
button[aria-current] { font-weight:600; background:var(--accent-light); color:var(--accent); }
button[aria-current] svg { color:currentColor; stroke-width:2; }
.service { font-size:var(--text-aux); gap:9px; min-height:37px; padding-inline:11px; }
@media (max-width:1100px) {
  .sidebar { padding-inline:11px; }
  .brand { padding-left:2px; }
  button { padding-inline:10px; gap:9px; }
}
@media (max-height:735px), (max-width:900px) {
  .brand { padding-top:48px; padding-bottom:21px; font-size:1.17rem; gap:4px; }
  .brand img { width:33px; }
  button { min-height:40px; }
}
</style>
