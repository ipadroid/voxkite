<script setup lang="ts">
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  Home,
  Mic,
  Volume2,
  FileText,
  Keyboard,
  Boxes,
  Settings,
  Code2,
  ChevronRight
} from 'lucide-vue-next'
import logoUrl from '@/assets/voxkite_logo.svg'
import { useRuntimeStore } from '@/stores/runtime'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const runtimeStore = useRuntimeStore()

const workbenchItems = [
  { path: '/', key: 'home', icon: Home },
  { path: '/asr', key: 'asr', icon: Mic },
  { path: '/tts', key: 'tts', icon: Volume2 },
  { path: '/text', key: 'text', icon: FileText },
  { path: '/dictation', key: 'dictation', icon: Keyboard }
]

const managementItems = [
  { path: '/models', key: 'models', icon: Boxes },
  { path: '/settings', key: 'settings', icon: Settings },
  { path: '/developer', key: 'developer', icon: Code2 }
]

const dotColor = computed(() => {
  switch (runtimeStore.snapshot.connState) {
    case 'connected':
      return 'bg-[#137C54]'
    case 'connecting':
    case 'reconnecting':
      return 'bg-[#A45B10]'
    case 'error':
      return 'bg-[#B54242]'
    default:
      return 'bg-[#677582]'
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
  <aside
    class="flex h-full shrink-0 flex-col border-r border-[var(--line)] bg-[var(--side)] select-none"
    style="width: var(--sidebar-width)"
    aria-label="主导航"
  >
    <!-- 顶部留出 macOS HiddenInset 交通灯窗口按钮区域并支持拖动 -->
    <div
      class="flex items-center gap-3 px-4 pt-10 pb-4"
      style="--wails-draggable: drag"
    >
      <img :src="logoUrl" alt="Voxkite" class="h-8 w-8 shrink-0" />
      <div class="min-w-0">
        <div class="text-base font-semibold leading-tight text-[var(--ink)]">{{ t('app.name') }}</div>
        <div class="text-xs font-medium tracking-wider text-[var(--muted)]">{{ t('app.tagline') }}</div>
      </div>
    </div>

    <nav class="flex-1 overflow-y-auto px-2.5 py-2 space-y-5">
      <div>
        <div class="px-2.5 pb-1.5 text-xs font-medium text-[var(--muted)]">
          {{ t('nav.workbench') }}
        </div>
        <ul class="space-y-0.5">
          <li v-for="item in workbenchItems" :key="item.path">
            <button
              type="button"
              class="flex w-full items-center gap-2.5 rounded-[7px] px-2.5 py-2 text-left text-sm font-medium transition-colors cursor-pointer"
              :class="
                route.path === item.path
                  ? 'bg-[var(--paper)] text-[var(--accent)] shadow-[0_1px_2px_rgba(23,37,46,0.05)]'
                  : 'text-[var(--ink)] hover:bg-white/60'
              "
              :aria-current="route.path === item.path ? 'page' : undefined"
              @click="navigate(item.path)"
            >
              <component :is="item.icon" class="h-4 w-4 shrink-0" aria-hidden="true" />
              <span class="truncate">{{ t(`nav.${item.key}`) }}</span>
            </button>
          </li>
        </ul>
      </div>

      <div>
        <div class="px-2.5 pb-1.5 text-xs font-medium text-[var(--muted)]">
          {{ t('nav.management') }}
        </div>
        <ul class="space-y-0.5">
          <li v-for="item in managementItems" :key="item.path">
            <button
              type="button"
              class="flex w-full items-center gap-2.5 rounded-[7px] px-2.5 py-2 text-left text-sm font-medium transition-colors cursor-pointer"
              :class="
                route.path === item.path
                  ? 'bg-[var(--paper)] text-[var(--accent)] shadow-[0_1px_2px_rgba(23,37,46,0.05)]'
                  : 'text-[var(--ink)] hover:bg-white/60'
              "
              :aria-current="route.path === item.path ? 'page' : undefined"
              @click="navigate(item.path)"
            >
              <component :is="item.icon" class="h-4 w-4 shrink-0" aria-hidden="true" />
              <span class="truncate">{{ t(`nav.${item.key}`) }}</span>
            </button>
          </li>
        </ul>
      </div>
    </nav>

    <div class="border-t border-[var(--line)] p-3">
      <button
        type="button"
        data-testid="sidebar-service-btn"
        class="flex w-full items-center justify-between rounded-[7px] px-2 py-1.5 text-left hover:bg-white/70 transition-colors cursor-pointer"
        :aria-label="t('home.serviceManageBtn')"
        @click="runtimeStore.openServiceDialog()"
      >
        <div class="min-w-0">
          <div class="flex items-center gap-1.5 text-xs font-semibold" :class="runtimeStore.isConnected ? 'text-[var(--green)]' : 'text-[var(--ink)]'">
            <span class="h-2 w-2 rounded-full shrink-0" :class="dotColor" aria-hidden="true" />
            <span data-testid="sidebar-service-status" class="truncate">{{ serviceLabel }}</span>
          </div>
        </div>
        <ChevronRight class="h-3.5 w-3.5 shrink-0 text-[var(--muted)]" aria-hidden="true" />
      </button>
    </div>
  </aside>
</template>
