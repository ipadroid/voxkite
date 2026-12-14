<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import SidebarNav from './SidebarNav.vue'
import ServiceControlDialog from './ServiceControlDialog.vue'
import OnboardingWizard from './OnboardingWizard.vue'
import { useRuntimeStore } from '@/stores/runtime'
import { useOnboardingStore } from '@/stores/onboarding'
import { useDictationStore } from '@/stores/dictation'
import { usePreferenceStore } from '@/stores/preferences'
import { useRuntimeEvents } from '@/composables/useRuntimeEvents'

useRuntimeEvents()

const { t, locale } = useI18n()
const router = useRouter()
const route = useRoute()
const store = useRuntimeStore()
const onboardingStore = useOnboardingStore()
const dictationStore = useDictationStore()
const prefStore = usePreferenceStore()

onMounted(() => {
  void prefStore.loadPreferences()
  void onboardingStore.init()
  dictationStore.subscribeEvents()
  void dictationStore.loadConfig()
})

onUnmounted(() => {
  dictationStore.unsubscribeEvents()
})

// 普通页脚运行健康时保持安静：仅未连接/连接中/异常时显示简短状态，
// 不常驻端口、进程或所有权文字（详见侧栏单一服务入口与服务对话框）。
const footerStatusText = computed(() => {
  switch (store.snapshot.connState) {
    case 'connecting':
      return t('status.connecting')
    case 'reconnecting':
      return t('status.reconnecting')
    case 'error':
      return t('status.error')
    case 'connected':
      return t('status.connected')
    default:
      return t('status.disconnected')
  }
})

const footerDotClass = computed(() => {
  switch (store.snapshot.connState) {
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

function toggleLocale() {
  locale.value = locale.value === 'zh-CN' ? 'en' : 'zh-CN'
}

function goToPermissionsSettings() {
  void dictationStore.hideHudPreview()
  void router.push({ path: '/settings', hash: '#permissions' })
}

// 真实听写会话由原生非激活 NSPanel HUD 显示（主窗口隐藏时同样可见），主窗口不再重复渲染 HUD。
// 投递受阻的保留文本仅在页脚提供显式复制入口，不构成重复悬浮窗；只有点击才写剪贴板。
const copyNotice = ref(false)
const copyFailedText = ref('')
let copyNoticeTimer: number | null = null

async function copyRetainedResult() {
  copyNotice.value = false
  copyFailedText.value = ''
  if (copyNoticeTimer !== null) {
    window.clearTimeout(copyNoticeTimer)
    copyNoticeTimer = null
  }
  let text = ''
  try {
    text = await dictationStore.copyRetainedResult()
    if (!text || !navigator?.clipboard?.writeText) {
      throw new Error('clipboard unavailable')
    }
    await navigator.clipboard.writeText(text)
    copyNotice.value = true
    copyNoticeTimer = window.setTimeout(() => {
      copyNotice.value = false
      copyNoticeTimer = null
    }, 3000)
  } catch {
    // 失败时把文本留在页脚供手动选中复制，不静默、无自动重试。
    copyFailedText.value = text || dictationStore.retainedText || ''
  }
}
</script>

<template>
  <div class="flex h-full w-full flex-col overflow-hidden bg-[var(--bg)]">
    <div class="flex min-h-0 flex-1 overflow-hidden">
      <SidebarNav />
      <div class="flex min-w-0 flex-1 flex-col">
        <div class="window-drag h-5 shrink-0 sm:h-6" data-testid="window-drag-strip" aria-hidden="true" />
        <main class="workspace-scroll min-h-0 flex-1 overflow-y-auto pb-5 sm:pb-6">
          <div class="workspace-canvas mx-auto" :data-page="route.name" data-testid="workspace-canvas">
            <slot />
          </div>
        </main>
      </div>
    </div>

    <footer class="flex h-[29px] shrink-0 items-center justify-between border-t border-[var(--line)] bg-[var(--paper)] px-4 text-xs text-[var(--muted)]">
      <div v-if="store.snapshot.connState !== 'connected'" class="flex items-center gap-2">
        <span class="h-1.5 w-1.5 rounded-full" :class="footerDotClass" aria-hidden="true" />
        <span>{{ footerStatusText }}</span>
      </div>
      <div v-else aria-hidden="true" />
      <div class="flex items-center gap-3">
        <button
          type="button"
          class="rounded px-1.5 py-0.5 hover:bg-[var(--bg)] hover:text-[var(--ink)] cursor-pointer"
          data-testid="open-onboarding-btn"
          @click="onboardingStore.openWizard()"
        >
          {{ t('app.openOnboarding') }}
        </button>
        <span v-if="copyNotice" data-testid="app-copy-notice" class="text-[var(--green)]" role="status">
          {{ t('app.copied') }}
        </span>
        <span v-if="copyFailedText" class="inline-flex items-center gap-1">
          <span>{{ t('app.copyFailedHint') }}</span>
          <span
            data-testid="app-copy-failed-text"
            tabindex="0"
            class="max-w-[240px] truncate rounded bg-[var(--bg)] px-1.5 py-0.5 text-[var(--ink)] select-all"
            :title="copyFailedText"
          >
            {{ copyFailedText }}
          </span>
        </span>
        <button
          v-if="dictationStore.retainedText"
          type="button"
          class="rounded px-1.5 py-0.5 hover:bg-[var(--bg)] hover:text-[var(--ink)] cursor-pointer"
          data-testid="app-copy-retained-btn"
          @click="copyRetainedResult"
        >
          {{ t('app.copyRetained') }}
        </button>
        <button
          type="button"
          class="rounded px-1.5 py-0.5 hover:bg-[var(--bg)] hover:text-[var(--ink)] cursor-pointer"
          aria-label="切换语言 / Switch Language"
          @click="toggleLocale"
        >
          {{ locale === 'zh-CN' ? 'EN' : '中文' }}
        </button>
      </div>
    </footer>

    <ServiceControlDialog />
    <OnboardingWizard />
  </div>
</template>
