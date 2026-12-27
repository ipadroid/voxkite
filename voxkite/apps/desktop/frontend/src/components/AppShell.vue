<script setup lang="ts">
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import SidebarNav from './SidebarNav.vue'
import ServiceControlDialog from './ServiceControlDialog.vue'
import OnboardingWizard from './OnboardingWizard.vue'
import { useOnboardingStore } from '@/stores/onboarding'
import { useDictationStore } from '@/stores/dictation'
import { usePreferenceStore } from '@/stores/preferences'
import { useRuntimeEvents } from '@/composables/useRuntimeEvents'

useRuntimeEvents()

const { t, locale } = useI18n()
const copyKey = /Mac/i.test(navigator.platform) ? '⌘C' : 'Ctrl+C'
const route = useRoute()
const onboardingStore = useOnboardingStore()
const dictationStore = useDictationStore()
const prefStore = usePreferenceStore()

watch(locale, value => { document.documentElement.lang = value }, { immediate: true })

onMounted(() => {
  const initialLocale = locale.value
  void prefStore.loadPreferences().then(() => {
    // Do not overwrite a toolbar switch made while native preferences were loading.
    const language = prefStore.preferences.general.language
    if (!prefStore.prefsError && locale.value === initialLocale && (language === 'en' || language === 'zh-CN')) {
      locale.value = language
    }
  })
  void onboardingStore.init()
  dictationStore.subscribeEvents()
  void dictationStore.loadConfig()
})

onUnmounted(() => {
  dictationStore.unsubscribeEvents()
  if (copyNoticeTimer !== null) window.clearTimeout(copyNoticeTimer)
})

const scrollRoot = ref<HTMLElement | null>(null)
watch(() => route.path, () => {
  if (scrollRoot.value) scrollRoot.value.scrollTop = 0
})

// 真实听写会话由原生非激活 NSPanel HUD 显示（主窗口隐藏时同样可见），主窗口不再重复渲染 HUD。
// 投递受阻的保留文本仅在页脚提供显式复制入口，不构成重复悬浮窗；只有点击才写剪贴板。
const copyNotice = ref(false)
const copyFailedText = ref('')
let copyNoticeTimer: number | null = null

watch(() => dictationStore.snapshot.sessionId, () => {
  copyFailedText.value = ''
  copyNotice.value = false
})

async function copyRetainedResult() {
  const sessionId = dictationStore.snapshot.sessionId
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
    if (sessionId !== dictationStore.snapshot.sessionId) return
    await navigator.clipboard.writeText(text)
    if (sessionId !== dictationStore.snapshot.sessionId) return
    copyNotice.value = true
    copyNoticeTimer = window.setTimeout(() => {
      copyNotice.value = false
      copyNoticeTimer = null
    }, 3000)
  } catch {
    // 失败时把文本留在页脚供手动选中复制，不静默、无自动重试。
    if (sessionId !== dictationStore.snapshot.sessionId) return
    copyFailedText.value = text || dictationStore.retainedText || ''
  }
}
</script>

<template>
  <div data-testid="app-shell" class="flex h-full w-full flex-col overflow-hidden overscroll-none bg-[var(--bg)]">
    <div class="flex min-h-0 flex-1 overflow-hidden">
      <SidebarNav />
      <div class="flex min-h-0 min-w-0 flex-1 flex-col">
        <div class="window-drag h-5 shrink-0 sm:h-6" data-testid="window-drag-strip" aria-hidden="true" />
        <main ref="scrollRoot" class="workspace-scroll min-h-0 flex-1 overflow-y-auto overscroll-none pb-5 sm:pb-6">
          <div class="workspace-canvas mx-auto" :data-page="route.name" data-testid="workspace-canvas">
            <slot />
          </div>
        </main>
      </div>
    </div>

    <footer v-if="dictationStore.retainedText || copyNotice || copyFailedText"
      class="flex flex-wrap shrink-0 gap-3 items-center justify-end border-t border-[var(--line)] py-2 px-4 text-xs text-[var(--muted)]">
        <span v-if="copyNotice" data-testid="app-copy-notice" class="text-[var(--green)]" role="status">
          {{ t('app.copied') }}
        </span>
        <span v-if="copyFailedText" class="inline-flex items-center gap-1">
          <span>{{ t('app.copyFailedHint', { key: copyKey }) }}</span>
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
    </footer>

    <ServiceControlDialog />
    <OnboardingWizard />
  </div>
</template>
