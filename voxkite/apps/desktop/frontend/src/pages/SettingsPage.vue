<script setup lang="ts">
import { computed, nextTick, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useDialogFocus } from '@/composables/useDialogFocus'
import { onBeforeRouteLeave, useRoute, useRouter } from 'vue-router'
import {
  CheckCircle2,
  Cpu,
  ExternalLink,
  Info,
  Mic,
  RefreshCw,
  Save,
  Server,
  Shield,
  Sliders
} from 'lucide-vue-next'
import AppearancePicker from '@/components/AppearancePicker.vue'
import PageHeader from '@/components/PageHeader.vue'
import RewriteModelHint from '@/components/RewriteModelHint.vue'
import StatusIndicator from '@/components/StatusIndicator.vue'
import logoUrl from '@/assets/voxkite_logo.svg'
import { useRuntimeStore } from '@/stores/runtime'
import { useModelsStore } from '@/stores/models'
import { isStreamingAsrModel } from '@/stores/speech'
import type { ModelViewItem } from '@/types/models'
import { applyFontSize, FONT_SIZE_PRESETS, normalizeCaptionPunctuation, normalizeRewriteProtection, usePreferenceStore } from '@/stores/preferences'
import { settingsMessages } from '@/locales/settings'
import type { CaptionPunctuationPolicy, PermissionKind, PermissionState, Preferences, RewriteProtectionPolicy } from '@/types/preferences'

const { locale } = useI18n()
const route = useRoute()
const router = useRouter()
const runtimeStore = useRuntimeStore()
const modelsStore = useModelsStore()
const prefStore = usePreferenceStore()

const msg = computed(() =>
  locale.value === 'en' ? settingsMessages.en : settingsMessages['zh-CN']
)

// 四页签：通用（含关于）、音频、服务与性能、隐私与权限；共用同一份草稿，切页不保存/不重置/不触发离开。
type SettingsTabId = 'general' | 'audio' | 'service' | 'privacy'
const activeTab = ref<SettingsTabId>('general')
const tabRefs = ref<Array<HTMLElement | null>>([])
const settingTabs = computed(() => [
  { id: 'general' as SettingsTabId, label: msg.value.tabs.general, icon: Sliders },
  { id: 'audio' as SettingsTabId, label: msg.value.tabs.audio, icon: Mic },
  { id: 'service' as SettingsTabId, label: msg.value.tabs.service, icon: Server },
  { id: 'privacy' as SettingsTabId, label: msg.value.tabs.privacy, icon: Shield }
])

function scrollIntoViewSafe(el: Element | null | undefined, block: ScrollLogicalPosition = 'start') {
  try {
    el?.scrollIntoView({ block })
  } catch {
    // jsdom 等无滚动实现环境忽略滚动，聚焦本身已完成
  }
}

function selectSettingsTab(tab: SettingsTabId, source: 'click' | 'keyboard' = 'click') {
  activeTab.value = tab
  void nextTick(() => {
    const panel = document.getElementById(`settings-panel-${tab}`)
    const scrollArea = panel?.closest('main')
    if (scrollArea) scrollArea.scrollTop = 0
    if (source === 'click') {
      // 点击切页后从组首开始：滚动到面板顶部并聚焦首个分组标题，Tab 顺序从组首进入。
      const heading = panel?.querySelector<HTMLElement>('[data-settings-panel-heading]')
      heading?.focus({ preventScroll: true })
    } else {
      // 键盘切换保持 ARIA 页签模式：焦点跟随选中页签，面板随后由 Tab 进入组首控件。
      const index = settingTabs.value.findIndex((t) => t.id === tab)
      const tabEl = document.getElementById(`settings-tab-${tab}`) ?? tabRefs.value[index]
      tabEl?.focus({ preventScroll: true })
    }
  })
}

function handleSettingsTabKeydown(event: KeyboardEvent, index: number) {
  const tabs = settingTabs.value
  if (tabs.length === 0) return
  let targetIndex: number | null = null
  if (event.key === 'ArrowRight') {
    targetIndex = (index + 1) % tabs.length
  } else if (event.key === 'ArrowLeft') {
    targetIndex = (index - 1 + tabs.length) % tabs.length
  } else if (event.key === 'Home') {
    targetIndex = 0
  } else if (event.key === 'End') {
    targetIndex = tabs.length - 1
  }
  if (targetIndex === null) return
  event.preventDefault()
  selectSettingsTab(tabs[targetIndex].id, 'keyboard')
}

watch(
  () => route.hash,
  (hash) => {
    if (hash === '#permissions') {
      activeTab.value = 'privacy'
      void nextTick(() => {
        scrollIntoViewSafe(document.getElementById('permissions'), 'center')
      })
    }
  },
  { immediate: true }
)

function clonePreferences(value: Preferences): Preferences {
  return JSON.parse(JSON.stringify(value)) as Preferences
}

// B8 统一草稿模型：baseline 为已保存值，draft 仅本地预览/编辑；只有统一保存才提交，取消一并恢复预览。
const baseline = ref<Preferences>(clonePreferences(prefStore.preferences))
const draft = reactive<Preferences>(clonePreferences(prefStore.preferences))
const baselineJson = computed(() => JSON.stringify(baseline.value))
const draftJson = computed(() => JSON.stringify(draft))
const isDirty = computed(() => draftJson.value !== baselineJson.value)

// 跨页校验：空闲秒数必须为有限非负数；保存时命中则定位到服务与性能页签的错误字段。
const idleSecondsInvalid = computed(
  () => !Number.isFinite(draft.performance.idleUnloadSeconds) || draft.performance.idleUnloadSeconds < 0
)
const showIdleSecondsError = ref(false)
watch(
  () => draft.performance.idleUnloadSeconds,
  (value) => {
    if (Number.isFinite(value) && value >= 0) {
      showIdleSecondsError.value = false
    }
  }
)

watch(
  () => prefStore.preferences,
  (next) => {
    const nextJson = JSON.stringify(next)
    if (!isDirty.value) {
      baseline.value = clonePreferences(next)
      Object.assign(draft, clonePreferences(next))
    } else if (nextJson === draftJson.value) {
      baseline.value = clonePreferences(next)
    } else if (
      next.textProcessing?.defaultMode &&
      next.textProcessing.defaultMode !== baseline.value.textProcessing.defaultMode &&
      draft.textProcessing.defaultMode === baseline.value.textProcessing.defaultMode
    ) {
      // 另一页面已成功保存默认文字模式且本页未单独编辑该项时，同步基线与草稿避免后续保存覆盖。
      baseline.value.textProcessing.defaultMode = next.textProcessing.defaultMode
      draft.textProcessing.defaultMode = next.textProcessing.defaultMode
    }
    if (
      next.textProcessing?.rewriteProtection !== baseline.value.textProcessing.rewriteProtection &&
      draft.textProcessing.rewriteProtection === baseline.value.textProcessing.rewriteProtection
    ) {
      baseline.value.textProcessing.rewriteProtection = next.textProcessing.rewriteProtection
      draft.textProcessing.rewriteProtection = next.textProcessing.rewriteProtection
    }
    // 编辑中收到外部变更时不覆盖草稿，避免未保存内容被静默冲掉。
  },
  { deep: true }
)

onMounted(() => {
  void prefStore.loadAll()
  // 四默认模型下拉经真实模型目录列表筛选（失败时仅自动项+保留已选值，不伪造目录）。
  void modelsStore.refreshCatalog()
})

function resetDraft() {
  showIdleSecondsError.value = false
  Object.assign(draft, clonePreferences(baseline.value))
  applyFontSize(baseline.value.general.fontSize)
  locale.value = baseline.value.general.language
}

const saveFailed = ref(false)
function handleCancel() {
  if (saveFailed.value) prefStore.prefsError = null
  saveFailed.value = false
  resetDraft()
}

async function handleSave() {
  if (prefStore.prefsSaving || !isDirty.value) {
    return
  }
  if (idleSecondsInvalid.value) {
    showIdleSecondsError.value = true
    activeTab.value = 'service'
    await nextTick()
    const input = document.getElementById('settings-idle-seconds')
    scrollIntoViewSafe(input, 'center')
    input?.focus()
    return
  }
  const payload: Preferences = clonePreferences(draft)
  // 强制维持隐私边界，绝不保存原始音频或开启遥测/云同步
  payload.privacy.saveAudio = false
  payload.privacy.telemetryEnabled = false
  payload.privacy.cloudSyncEnabled = false

  const ok = await prefStore.savePreferences(payload)
  saveFailed.value = !ok
  if (!ok) {
    await nextTick()
    scrollIntoViewSafe(document.querySelector('[data-testid="settings-error"]'), 'center')
  }
  if (ok) {
    // 后端性能事务已在 SavePreferences 内应用空闲秒数/开关与常驻优先级（忙时回滚并报错，可重试）。
    baseline.value = clonePreferences(prefStore.preferences)
    Object.assign(draft, clonePreferences(prefStore.preferences))
    locale.value = payload.general.language
    void runtimeStore.refreshSnapshot()
    const devicesOk = await prefStore.applyDeviceSelections(
      payload.audio.inputDeviceId,
      payload.audio.outputDeviceId
    )
    if (!devicesOk) {
      // 设备已拔出等：草稿回到系统默认（store 已回退），重新保存即可持久化默认选择。
      Object.assign(draft.audio, clonePreferences(prefStore.preferences).audio)
      baseline.value = clonePreferences(prefStore.preferences)
      Object.assign(draft, clonePreferences(prefStore.preferences))
    }
  }
  // 保存失败时草稿与预览保留，顶部保存按钮可直接重试，错误在 sticky 头下方各页签可见。
}

// 外观仅预览，绝不提前提交其他字段（B8）。
function handleLanguageChange() {
  locale.value = draft.general.language
}

function handleFontSizeSelect(size: number) {
  draft.general.fontSize = size
  applyFontSize(size)
}

const textModeDesc = computed(() => {
  switch (draft.textProcessing.defaultMode) {
    case 'raw':
      return msg.value.audio.textModeDescRaw
    case 'smart':
      return msg.value.audio.textModeDescSmart
    case 'rewrite':
      return msg.value.audio.textModeDescRewrite
    default:
      return msg.value.audio.textModeDescFast
  }
})

const isExternalService = computed(() => runtimeStore.snapshot.ownership === 'external')
const isManagedRunning = computed(
  () =>
    runtimeStore.snapshot.ownership === 'managed' &&
    (runtimeStore.snapshot.connState === 'connected' || runtimeStore.snapshot.healthy)
)

const rewriteProtection = computed<RewriteProtectionPolicy>({
  get: () => normalizeRewriteProtection(draft.textProcessing.rewriteProtection),
  set: (value) => {
    if (value === 'strict' && !baseline.value.textProcessing.rewriteProtection) {
      draft.textProcessing.rewriteProtection = undefined
      return
    }
    draft.textProcessing.rewriteProtection = value
  }
})

const rewriteProtectionDesc = computed(() => {
  switch (rewriteProtection.value) {
    case 'balanced':
      return msg.value.audio.rewriteProtectionDescBalanced
    case 'off':
      return msg.value.audio.rewriteProtectionDescOff
    default:
      return msg.value.audio.rewriteProtectionDescStrict
  }
})

const showRewriteRestartNotice = computed(() => {
  if (!isManagedRunning.value) return false
  const llmChanged = (draft.audio.llmModel ?? '') !== (baseline.value.audio.llmModel ?? '')
  const protectionChanged =
    normalizeRewriteProtection(draft.textProcessing.rewriteProtection) !==
    normalizeRewriteProtection(baseline.value.textProcessing.rewriteProtection)
  return llmChanged || protectionChanged
})

type AudioModelField = 'asrModel' | 'ttsModel' | 'llmModel' | 'captionModel'
function makeAudioModelField(field: AudioModelField) {
  return computed<string>({
    get: () => draft.audio[field] ?? '',
    set: (value) => {
      draft.audio[field] = value
    }
  })
}
const asrModel = makeAudioModelField('asrModel')
const ttsModel = makeAudioModelField('ttsModel')
const llmModel = makeAudioModelField('llmModel')
const captionModel = makeAudioModelField('captionModel')
const captionPunctuation = computed<CaptionPunctuationPolicy>({
  get: () => normalizeCaptionPunctuation(draft.audio.captionPunctuation),
  set: (value) => {
    draft.audio.captionPunctuation = normalizeCaptionPunctuation(value)
  }
})
const captionPunctuationNote = computed(() => {
  if (captionPunctuation.value === 'raw') return msg.value.audio.captionPunctuationNoteRaw
  const modelId =
    captionPunctuation.value === 'accurate' ? 'sensevoice-int8' : 'ct-transformer-zh-en-int8'
  const base = (
    captionPunctuation.value === 'accurate'
      ? msg.value.audio.captionPunctuationNoteAccurateBase
      : msg.value.audio.captionPunctuationNoteAutoBase
  ).replace('{model}', modelId)

  // 目录未知（尚未返回或为空）时保守提示，不误报未安装或错误
  if (modelsStore.models.length === 0) {
    return base
  }
  const entry = modelsStore.models.find((m) => m.id === modelId)
  if (!entry) {
    return base
  }
  const state = (entry.state || '').toUpperCase()
  const blocked =
    (entry.verification || '').toLowerCase() === 'blocked' ||
    state === 'BLOCKED' ||
    state === 'DISABLED' ||
    Boolean(entry.blockedReason)
  const installed =
    entry.installedOnDisk || ['INSTALLED', 'VERIFIED', 'READY', 'LOADED'].includes(state)
  const loaded = state === 'READY' || state === 'LOADED'
  const restricted =
    blocked ||
    ((entry.verification || '').toLowerCase() === 'unverified' &&
      !loaded &&
      !entry.localStartupAllowed &&
      Boolean(draft.performance.restrictModelStartup))

  if (!installed) {
    return `${base}${msg.value.audio.captionPunctuationStateMissing}`
  }
  if (restricted) {
    return `${base}${msg.value.audio.captionPunctuationStateRestricted}`
  }
  if (loaded) {
    return `${base}${msg.value.audio.captionPunctuationStateReady}`
  }
  return `${base}${msg.value.audio.captionPunctuationStateInstalled}`
})

type ModelOption = { id: string; unavailable?: boolean }

function isSelectableInstalledModel(item: ModelViewItem): boolean {
  const state = (item.state || '').toUpperCase()
  const installed =
    item.installedOnDisk || ['INSTALLED', 'VERIFIED', 'READY', 'LOADED'].includes(state)
  const blocked =
    (item.verification || '').toLowerCase() === 'blocked' ||
    state === 'BLOCKED' ||
    state === 'DISABLED' ||
    Boolean(item.blockedReason)
  return installed && !blocked
}

// 已选值离线缺失（目录无此项/未安装/被禁用）时保留为单独选项并标注不可用，不静默回落到自动。
function modelOptionsWithRetained(list: ModelViewItem[], selected: string): ModelOption[] {
  const options = list.map((item) => ({ id: item.id }))
  if (selected && !list.some((item) => item.id === selected)) {
    options.push({ id: selected, unavailable: true })
  }
  return options
}

const asrModelOptions = computed(() =>
  modelOptionsWithRetained(
    modelsStore.models.filter(
      (item) =>
        isSelectableInstalledModel(item) &&
        !isStreamingAsrModel(item) &&
        (item.task === 'asr' || (item.abilityGroup === 'asr_vad' && item.task !== 'vad'))
    ),
    asrModel.value
  )
)
const ttsModelOptions = computed(() =>
  modelOptionsWithRetained(
    modelsStore.models.filter(
      (item) =>
        isSelectableInstalledModel(item) && (item.task === 'tts' || item.abilityGroup === 'tts')
    ),
    ttsModel.value
  )
)
const llmModelOptions = computed(() =>
  modelOptionsWithRetained(
    modelsStore.models.filter(
      (item) =>
        isSelectableInstalledModel(item) &&
        item.task !== 'punctuation' &&
        (item.task === 'llm' || item.task === 'text' || item.abilityGroup === 'text')
    ),
    llmModel.value
  )
)
// 流式字幕列出所有已安装的 true_streaming 模型；普通识别（上方）不含流式模型。
const captionModelOptions = computed(() =>
  modelOptionsWithRetained(
    modelsStore.models.filter(
      (item) => isSelectableInstalledModel(item) && isStreamingAsrModel(item)
    ),
    captionModel.value
  )
)
// 文本模型仅在当前服务明确支持文本能力（capability available）时可选择。
const textServiceSupported = computed(
  () => runtimeStore.snapshot.ownership !== 'external' && runtimeStore.snapshot.capabilities.text.status === 'available'
)

// 离开提醒：页内跳转（词典/历史入口、模型目录、开发者）与路由离开共用同一确认框。
const leaveOpen = ref(false)
const pendingLeave = ref<(() => void) | null>(null)
const leaveDialog = ref<HTMLElement | null>(null)
useDialogFocus(leaveDialog, leaveOpen, {
  onEscape: cancelLeave,
  initialFocusSelector: '[data-testid="settings-leave-stay"]'
})

function requestLeave(action: () => void) {
  if (!isDirty.value) {
    action()
    return
  }
  pendingLeave.value = action
  leaveOpen.value = true
}

function confirmLeave() {
  resetDraft()
  leaveOpen.value = false
  const action = pendingLeave.value
  pendingLeave.value = null
  action?.()
}

function cancelLeave() {
  leaveOpen.value = false
  pendingLeave.value = null
}

function handleLeaveKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' || event.key === 'esc') {
    cancelLeave()
  }
}

function gotoDictation(tab?: 'dictionary' | 'history') {
  requestLeave(() => {
    void router.push({ path: '/dictation', query: tab ? { tab } : {} })
  })
}

function gotoModels() {
  requestLeave(() => {
    void router.push('/models')
  })
}

function gotoDeveloper() {
  requestLeave(() => {
    void router.push('/developer')
  })
}

try {
  onBeforeRouteLeave((to, _from, next) => {
    if (!isDirty.value) {
      next()
      return
    }
    pendingLeave.value = () => {
      void router.push(to.fullPath)
    }
    leaveOpen.value = true
    next(false)
  })
} catch {
  // 直接挂载（非路由页面上下文）时无路由守卫，页内跳转提醒仍由 requestLeave 覆盖。
}

function permissionBadgeClass(state: PermissionState): string {
  switch (state) {
    case 'granted':
      return 'bg-[var(--green-light)] text-[var(--green)]'
    case 'denied':
    case 'restricted':
      return 'bg-[var(--danger-light)] text-[var(--danger)]'
    case 'not_determined':
      return 'bg-[var(--warn-light)] text-[var(--warn)]'
    default:
      return 'bg-[var(--bg)] text-[var(--muted)]'
  }
}

const permissionRows = computed(() => [
  {
    key: 'microphone' as PermissionKind,
    label: msg.value.permissions.microphone,
    status: prefStore.permissions.microphone
  },
  {
    key: 'accessibility' as PermissionKind,
    label: msg.value.permissions.accessibility,
    status: prefStore.permissions.accessibility
  },
  {
    key: 'input_monitoring' as PermissionKind,
    label: msg.value.permissions.inputMonitoring,
    status: prefStore.permissions.inputMonitoring
  }
])
</script>

<template>
  <div class="settings-page space-y-5">
    <!-- sticky 顶部页签头：PageHeader actions 放唯一取消/保存，与四页签始终可见；流内 sticky 不遮挡滚动内容 -->
    <div class="settings-sticky-header sticky top-0 z-20 bg-[var(--bg)] pb-3" data-testid="settings-sticky-header">
      <PageHeader :title="msg.pageTitle" :subtitle="msg.pageSubtitle">
        <template #actions>
          <StatusIndicator :status="runtimeStore.snapshot.connState" />
          <span v-if="isDirty" class="v-text-aux text-[var(--warn)]" data-testid="settings-unsaved-hint">
            {{ msg.unsavedHint }}
          </span>
          <span
            v-if="prefStore.prefsSavedAt && !isDirty"
            class="inline-flex items-center gap-1.5 v-text-aux text-[var(--green)]"
          >
            <CheckCircle2 class="h-4 w-4" aria-hidden="true" />
            <span data-testid="settings-saved-hint">{{ msg.savedHint }}</span>
          </span>
          <button
            type="button"
            class="v-btn v-btn-secondary settings-btn"
            data-testid="settings-cancel-btn"
            :disabled="!isDirty || prefStore.prefsSaving"
            @click="handleCancel"
          >
            {{ msg.cancelBtn }}
          </button>
          <button
            type="button"
            class="v-btn v-btn-primary settings-btn"
            data-testid="settings-save-btn"
            :disabled="!isDirty || prefStore.prefsSaving"
            @click="handleSave"
          >
            <Save class="h-4 w-4 shrink-0" aria-hidden="true" />
            {{ prefStore.prefsSaving ? msg.saving : msg.saveChangesBtn }}
          </button>
        </template>
      </PageHeader>

      <div
        role="tablist"
        :aria-label="msg.tabsLabel"
        class="settings-tabs flex flex-wrap items-center gap-1.5 border-b border-[var(--line)] pb-3"
        data-testid="settings-tabs"
      >
        <button
          v-for="(tab, idx) in settingTabs"
          :id="`settings-tab-${tab.id}`"
          :key="tab.id"
          :ref="(el) => { tabRefs[idx] = el as HTMLElement | null }"
          type="button"
          role="tab"
          :data-testid="`settings-tab-${tab.id}`"
          :aria-selected="activeTab === tab.id"
          :aria-controls="`settings-panel-${tab.id}`"
          :tabindex="activeTab === tab.id ? 0 : -1"
          class="settings-tab v-text-body inline-flex min-w-0 items-center gap-1.5 rounded-[var(--radius-control)] px-3 py-2 font-medium transition-colors"
          :class="
            activeTab === tab.id
              ? 'bg-[var(--accent-light)] text-[var(--accent)]'
              : 'text-[var(--muted)] hover:bg-[var(--paper)] hover:text-[var(--ink)]'
          "
          @click="selectSettingsTab(tab.id, 'click')"
          @keydown="handleSettingsTabKeydown($event, idx)"
        >
          <component :is="tab.icon" class="h-4 w-4 shrink-0" aria-hidden="true" />
          {{ tab.label }}
        </button>
      </div>
    </div>

    <div
      v-if="prefStore.inputDeviceMissing || prefStore.outputDeviceMissing"
      class="rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-4 py-3 v-text-aux text-[var(--danger)]"
      data-testid="settings-device-notice"
      role="alert"
    >
      {{ msg.audio.deviceDisconnected }}
    </div>

    <div
      v-if="prefStore.prefsError"
      class="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-4 py-3 v-text-aux text-[var(--danger)]"
      data-testid="settings-error"
      role="alert"
    >
      <span>{{ prefStore.prefsError }}</span>
      <button type="button" class="settings-btn underline" :disabled="prefStore.prefsSaving" @click="saveFailed ? handleSave() : prefStore.loadPreferences()">
        {{ msg.retryBtn }}
      </button>
    </div>

    <div class="w-full space-y-4" data-testid="settings-groups" :inert="prefStore.prefsSaving">
      <div
        v-if="activeTab === 'general'"
        id="settings-panel-general"
        role="tabpanel"
        aria-labelledby="settings-tab-general"
        data-testid="settings-panel-general"
        class="settings-panel space-y-4"
      >
      <!-- 通用 -->
      <section class="v-card settings-group p-5" :aria-label="msg.general.title">
        <div class="settings-group-head sr-only">
          <h2
            tabindex="-1"
            data-settings-panel-heading
            class="flex items-center gap-2 v-text-title font-semibold text-[var(--ink)]"
          >
            <Sliders class="h-4 w-4 shrink-0 text-[var(--accent)]" aria-hidden="true" />
            {{ msg.general.title }}
          </h2>
        </div>

        <AppearancePicker />

        <div class="settings-row">
          <div class="settings-row__label">
            <label for="settings-language" class="block v-text-body font-medium text-[var(--ink)]">{{ msg.general.language }}</label>
            <span class="sr-only">{{ msg.general.languageDesc }}</span>
          </div>
          <div class="settings-control">
            <select
              id="settings-language"
              v-model="draft.general.language"
              data-testid="select-language"
              class="settings-field v-text-body"
              @change="handleLanguageChange"
            >
              <option value="zh-CN">简体中文</option>
              <option value="en">English</option>
            </select>
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <label for="settings-font-size" class="block v-text-body font-medium text-[var(--ink)]">{{ msg.general.fontSize }}</label>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.general.fontSizeDesc }}</span>
          </div>
          <div class="settings-control">
            <select
              id="settings-font-size"
              :value="draft.general.fontSize"
              data-testid="select-font-size"
              class="settings-field v-text-body"
              @change="handleFontSizeSelect(Number(($event.target as HTMLSelectElement).value))"
            >
              <option
                v-for="size in FONT_SIZE_PRESETS"
                :key="size"
                :value="size"
                :data-testid="`font-size-option-${size}`"
              >
                {{ msg.general.fontSizeOptions[size] }}
              </option>
            </select>
          </div>
        </div>

        <label class="settings-row settings-switch-row">
          <span class="settings-row__label">
            <span class="block v-text-body font-medium text-[var(--ink)]">{{ msg.general.hideToTray }}</span>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.general.hideToTrayDesc }}</span>
          </span>
          <span class="settings-control settings-control--switch">
            <input v-model="draft.general.hideToTrayOnClose" type="checkbox" class="settings-switch" data-testid="toggle-hide-tray" />
          </span>
        </label>

        <label class="settings-row settings-switch-row">
          <span class="settings-row__label">
            <span class="block v-text-body font-medium text-[var(--ink)]">{{ msg.general.keepDaemon }}</span>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.general.keepDaemonDesc }}</span>
          </span>
          <span class="settings-control settings-control--switch">
            <input v-model="draft.general.keepDaemonOnExit" type="checkbox" class="settings-switch" data-testid="toggle-keep-daemon" />
          </span>
        </label>
      </section>

      <!-- 关于 Voxkite（通用页签末尾） -->
      <section class="v-card settings-group p-5" data-testid="about-card">
        <div class="flex flex-wrap items-center justify-between gap-4">
          <div class="flex min-w-0 items-center gap-3">
            <img :src="logoUrl" alt="" class="h-10 w-10 shrink-0" />
            <div class="min-w-0">
              <h2 class="v-text-title font-semibold text-[var(--ink)]">{{ msg.about.title }}</h2>
              <p class="v-text-aux text-[var(--muted)]">{{ msg.about.subtitle }}</p>
            </div>
          </div>
          <div class="v-text-aux text-[var(--muted)]">
            <div>{{ msg.about.versionLabel }}: {{ runtimeStore.snapshot.version || '—' }}</div>
          </div>
        </div>
        <div class="mt-3 space-y-1 border-t border-[var(--line)] pt-3 v-text-aux text-[var(--muted)]">
          <p>{{ msg.about.licenseNote }}</p>
          <p>{{ msg.about.updateNote }}</p>
        </div>
      </section>
      </div>

      <div
        v-if="activeTab === 'audio'"
        id="settings-panel-audio"
        role="tabpanel"
        aria-labelledby="settings-tab-audio"
        data-testid="settings-panel-audio"
        class="settings-panel space-y-4"
      >
      <!-- 音频与文本默认偏好 -->
      <section class="v-card settings-group p-5" :aria-label="msg.audio.title">
        <div class="settings-group-head flex flex-wrap items-center justify-between gap-3">
          <h2
            tabindex="-1"
            data-settings-panel-heading
            class="flex items-center gap-2 v-text-title font-semibold text-[var(--ink)]"
          >
            <Mic class="h-4 w-4 shrink-0 text-[var(--accent)]" aria-hidden="true" />
            {{ msg.audio.title }}
          </h2>
          <button
            type="button"
            class="v-btn v-btn-secondary settings-btn"
            data-testid="settings-refresh-devices-btn"
            :disabled="prefStore.devicesLoading"
            @click="prefStore.loadDevices()"
          >
            <RefreshCw class="h-4 w-4 shrink-0" aria-hidden="true" />
            {{ msg.audio.refreshDevices }}
          </button>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <label for="settings-input-device" class="block v-text-body font-medium text-[var(--ink)]">{{ msg.audio.inputDevice }}</label>
          </div>
          <div class="settings-control">
            <select
              id="settings-input-device"
              v-model="draft.audio.inputDeviceId"
              data-testid="select-input-device"
              :disabled="Boolean(prefStore.devicesError)"
              class="settings-field v-text-body"
            >
              <option value="">{{ msg.audio.inputDeviceDefault }}</option>
              <option v-for="dev in prefStore.inputDevices" :key="dev.id" :value="dev.id">
                {{ dev.name }}{{ dev.isDefault ? '（默认）' : '' }}
              </option>
            </select>
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <label for="settings-output-device" class="block v-text-body font-medium text-[var(--ink)]">{{ msg.audio.outputDevice }}</label>
          </div>
          <div class="settings-control">
            <select
              id="settings-output-device"
              v-model="draft.audio.outputDeviceId"
              data-testid="select-output-device"
              :disabled="Boolean(prefStore.devicesError)"
              class="settings-field v-text-body"
            >
              <option value="">{{ msg.audio.outputDeviceDefault }}</option>
              <option v-for="dev in prefStore.outputDevices" :key="dev.id" :value="dev.id">
                {{ dev.name }}{{ dev.isDefault ? '（默认）' : '' }}
              </option>
            </select>
          </div>
        </div>

        <p v-if="prefStore.devicesError" class="pt-3 v-text-aux text-[var(--muted)]" data-testid="settings-device-follow-note">
          {{ msg.audio.deviceFollowSystemNote }}
        </p>

        <div class="settings-row">
          <div class="settings-row__label">
            <label for="settings-asr-model" class="block v-text-body font-medium text-[var(--ink)]">{{ msg.audio.asrModel }}</label>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.audio.asrModelDesc }}</span>
          </div>
          <div class="settings-control">
            <select id="settings-asr-model" v-model="asrModel" data-testid="select-asr-model" class="settings-field v-text-body">
              <option value="">{{ msg.audio.modelAuto }}</option>
              <option v-for="opt in asrModelOptions" :key="opt.id" :value="opt.id">
                {{ opt.id }}{{ opt.unavailable ? (locale === 'en' ? ` (${msg.audio.modelUnavailable})` : `（${msg.audio.modelUnavailable}）`) : '' }}
              </option>
            </select>
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <label for="settings-caption-model" class="block v-text-body font-medium text-[var(--ink)]">{{ msg.audio.captionModel }}</label>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.audio.captionModelDesc }}</span>
          </div>
          <div class="settings-control">
            <select id="settings-caption-model" v-model="captionModel" data-testid="select-caption-model" class="settings-field v-text-body">
              <option value="">{{ msg.audio.modelAuto }}</option>
              <option v-for="opt in captionModelOptions" :key="opt.id" :value="opt.id">
                {{ opt.id }}{{ opt.unavailable ? (locale === 'en' ? ` (${msg.audio.modelUnavailable})` : `（${msg.audio.modelUnavailable}）`) : '' }}
              </option>
            </select>
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <label for="settings-caption-punctuation" class="block v-text-body font-medium text-[var(--ink)]">{{ msg.audio.captionPunctuation }}</label>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.audio.captionPunctuationDesc }}</span>
            <span class="mt-1 block v-text-aux text-[var(--muted)]" data-testid="caption-punctuation-note">
              {{ captionPunctuationNote }}
              <button
                type="button"
                data-testid="caption-punctuation-models-link"
                class="ml-1 inline underline text-[var(--accent)]"
                @click="requestLeave(() => router.push('/models'))"
              >
                {{ msg.audio.captionPunctuationModelsLink }}
              </button>
            </span>
          </div>
          <div class="settings-control">
            <select id="settings-caption-punctuation" v-model="captionPunctuation" data-testid="select-caption-punctuation" class="settings-field v-text-body">
              <option value="raw">{{ msg.audio.captionPunctuationRaw }}</option>
              <option value="auto">{{ msg.audio.captionPunctuationAuto }}</option>
              <option value="accurate">{{ msg.audio.captionPunctuationAccurate }}</option>
            </select>
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <label for="settings-tts-model" class="block v-text-body font-medium text-[var(--ink)]">{{ msg.audio.ttsModel }}</label>
          </div>
          <div class="settings-control">
            <select id="settings-tts-model" v-model="ttsModel" data-testid="select-tts-model" class="settings-field v-text-body">
              <option value="">{{ msg.audio.modelAuto }}</option>
              <option v-for="opt in ttsModelOptions" :key="opt.id" :value="opt.id">
                {{ opt.id }}{{ opt.unavailable ? (locale === 'en' ? ` (${msg.audio.modelUnavailable})` : `（${msg.audio.modelUnavailable}）`) : '' }}
              </option>
            </select>
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <label for="settings-llm-model" class="block v-text-body font-medium text-[var(--ink)]">{{ msg.audio.llmModel }}</label>
            <span v-if="!textServiceSupported" class="block v-text-aux text-[var(--muted)]" data-testid="settings-llm-model-note">
              {{ msg.audio.llmModelUnsupported }}
            </span>
          </div>
          <div class="settings-control">
            <select
              id="settings-llm-model"
              v-model="llmModel"
              data-testid="select-llm-model"
              :disabled="!textServiceSupported"
              class="settings-field v-text-body"
            >
              <option value="">{{ msg.audio.modelAuto }}</option>
              <option v-for="opt in llmModelOptions" :key="opt.id" :value="opt.id">
                {{ opt.id }}{{ opt.unavailable ? (locale === 'en' ? ` (${msg.audio.modelUnavailable})` : `（${msg.audio.modelUnavailable}）`) : '' }}
              </option>
            </select>
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <label for="settings-text-mode" class="block v-text-body font-medium text-[var(--ink)]">{{ msg.audio.textMode }}</label>
            <span class="block v-text-aux text-[var(--muted)]" data-testid="settings-text-mode-desc">{{ textModeDesc }}</span>
            <span class="block v-text-aux text-[var(--muted)]" data-testid="settings-text-mode-scope">{{ msg.audio.textModeScopeNote }}</span>
            <RewriteModelHint
              v-if="draft.textProcessing.defaultMode === 'smart' || draft.textProcessing.defaultMode === 'rewrite'"
              :preferred-model-id="llmModel"
              class="mt-1 block"
            />
          </div>
          <div class="settings-control">
            <select
              id="settings-text-mode"
              v-model="draft.textProcessing.defaultMode"
              data-testid="select-text-mode"
              class="settings-field v-text-body"
            >
              <option value="fast">{{ msg.audio.textModeFast }}</option>
              <option value="raw">{{ msg.audio.textModeRaw }}</option>
              <option value="smart">{{ msg.audio.textModeSmart }}</option>
              <option value="rewrite">{{ msg.audio.textModeRewrite }}</option>
            </select>
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <label for="settings-rewrite-protection" class="block v-text-body font-medium text-[var(--ink)]">{{ msg.audio.rewriteProtection }}</label>
            <span class="block v-text-aux text-[var(--muted)]" data-testid="settings-rewrite-protection-desc">{{ rewriteProtectionDesc }}</span>
            <span
              v-if="isExternalService"
              class="mt-1 block v-text-aux text-[var(--muted)]"
              data-testid="settings-rewrite-protection-external"
            >
              {{ msg.audio.rewriteProtectionExternal }}
            </span>
            <span
              v-if="showRewriteRestartNotice"
              class="mt-1 block v-text-aux text-[var(--warn)]"
              data-testid="settings-rewrite-restart-notice"
            >
              {{ msg.audio.rewriteRestartNotice }}
            </span>
          </div>
          <div class="settings-control">
            <select
              id="settings-rewrite-protection"
              v-model="rewriteProtection"
              data-testid="select-rewrite-protection"
              :disabled="isExternalService"
              class="settings-field v-text-body"
            >
              <option value="strict">{{ msg.audio.rewriteProtectionStrict }}</option>
              <option value="balanced">{{ msg.audio.rewriteProtectionBalanced }}</option>
              <option value="off">{{ msg.audio.rewriteProtectionOff }}</option>
            </select>
          </div>
        </div>

        <label class="settings-row settings-switch-row">
          <span class="settings-row__label">
            <span class="block v-text-body font-medium text-[var(--ink)]">{{ msg.audio.autoGain }}</span>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.audio.autoGainDesc }}</span>
          </span>
          <span class="settings-control settings-control--switch">
            <input v-model="draft.audio.autoGain" type="checkbox" class="settings-switch" data-testid="toggle-auto-gain" />
          </span>
        </label>
      </section>
      </div>

      <div
        v-if="activeTab === 'service'"
        id="settings-panel-service"
        role="tabpanel"
        aria-labelledby="settings-tab-service"
        data-testid="settings-panel-service"
        class="settings-panel space-y-4"
      >
      <!-- 本地服务入口与模型目录 -->
      <section class="v-card settings-group p-5" :aria-label="msg.service.title">
        <div class="settings-group-head flex flex-wrap items-center justify-between gap-3">
          <h2
            tabindex="-1"
            data-settings-panel-heading
            class="flex items-center gap-2 v-text-title font-semibold text-[var(--ink)]"
          >
            <Server class="h-4 w-4 shrink-0 text-[var(--accent)]" aria-hidden="true" />
            {{ msg.service.title }}
          </h2>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <span class="block v-text-body font-medium text-[var(--ink)]">{{ msg.service.statusLabel }}</span>
          </div>
          <div class="settings-control">
            <StatusIndicator :status="runtimeStore.snapshot.connState" />
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <span class="block v-text-body font-medium text-[var(--ink)]">{{ msg.service.endpointLabel }}</span>
          </div>
          <div class="settings-control">
            <span class="settings-endpoint break-all text-right font-mono v-text-aux text-[var(--ink)]">
              {{ runtimeStore.snapshot.endpoint || msg.service.internalOnly }}
            </span>
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <span class="block v-text-body font-medium text-[var(--ink)]">{{ msg.general.modelDir }}</span>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.general.modelDirDesc }}</span>
            <span class="mt-1 block break-all font-mono v-text-aux text-[var(--ink)]" data-testid="settings-model-dir">
              {{ draft.general.modelCacheDir || msg.general.modelDirAuto }}
            </span>
          </div>
          <div class="settings-control">
            <button
              type="button"
              class="v-btn v-btn-secondary settings-btn"
              data-testid="settings-goto-models-btn"
              @click="gotoModels"
            >
              {{ msg.general.modelDirConfigBtn }}
            </button>
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-control settings-control--actions">
            <button
              type="button"
              class="v-btn v-btn-secondary settings-btn"
              data-testid="settings-manage-service-btn"
              @click="runtimeStore.openServiceDialog()"
            >
              <Server class="h-4 w-4 shrink-0" aria-hidden="true" />
              {{ msg.service.manageBtn }}
            </button>
            <button
              type="button"
              class="v-btn v-btn-secondary settings-btn"
              data-testid="settings-developer-btn"
              @click="gotoDeveloper"
            >
              <Info class="h-4 w-4 shrink-0" aria-hidden="true" />
              {{ msg.service.diagBtn }}
            </button>
          </div>
        </div>
      </section>

      <!-- 性能与空闲卸载 -->
      <section class="v-card settings-group p-5" :aria-label="msg.performance.title">
        <div class="settings-group-head flex flex-wrap items-center justify-between gap-3">
          <h2 class="flex items-center gap-2 v-text-title font-semibold text-[var(--ink)]">
            <Cpu class="h-4 w-4 shrink-0 text-[var(--accent)]" aria-hidden="true" />
            {{ msg.performance.title }}
          </h2>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <label for="settings-perf-profile" class="block v-text-body font-medium text-[var(--ink)]">{{ msg.performance.profile }}</label>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.performance.profileDesc }}</span>
            <span class="mt-1 block v-text-aux text-[var(--muted)]" data-testid="settings-profile-note">
              {{ msg.performance.profileSavedOnly }}
            </span>
            <span
              v-if="runtimeStore.snapshot.ownership === 'external'"
              class="mt-1 block v-text-aux text-[var(--muted)]"
              data-testid="settings-performance-pending"
            >
              {{ msg.performance.performancePendingExternal }}
            </span>
            <span
              v-else-if="runtimeStore.snapshot.ownership === 'managed' && runtimeStore.snapshot.managedIdleTimeout"
              data-testid="settings-applied-timeout"
              class="mt-1 block v-text-aux text-[var(--muted)]"
            >
              {{ locale === 'en' ? 'Current service idle timeout' : '当前服务空闲超时' }}
              {{ runtimeStore.snapshot.managedIdleTimeout }}
            </span>
          </div>
          <div class="settings-control">
            <select
              id="settings-perf-profile"
              v-model="draft.performance.profile"
              data-testid="select-perf-profile"
              class="settings-field v-text-body"
            >
              <option value="eco">{{ msg.performance.profileEco }}</option>
              <option value="balanced">{{ msg.performance.profileBalanced }}</option>
            </select>
          </div>
        </div>

        <label class="settings-row settings-switch-row">
          <span class="settings-row__label">
            <span class="block v-text-body font-medium text-[var(--ink)]">{{ msg.performance.restrict }}</span>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.performance.restrictHint }}</span>
          </span>
          <span class="settings-control settings-control--switch">
            <input v-model="draft.performance.restrictModelStartup" type="checkbox"
              class="settings-switch" data-testid="toggle-restrict-models" />
          </span>
        </label>

        <label class="settings-row settings-switch-row">
          <span class="settings-row__label">
            <span class="block v-text-body font-medium text-[var(--ink)]">{{ msg.performance.idleUnload }}</span>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.performance.idleUnloadDesc }}</span>
          </span>
          <span class="settings-control settings-control--switch">
            <input
              v-model="draft.performance.idleUnloadEnabled"
              type="checkbox"
              class="settings-switch"
              data-testid="toggle-idle-unload"
            />
          </span>
        </label>

        <div class="settings-row">
          <div class="settings-row__label">
            <label for="settings-idle-seconds" class="block v-text-body font-medium text-[var(--ink)]">{{ msg.performance.idleSeconds }}</label>
            <span
              v-if="showIdleSecondsError"
              id="settings-idle-seconds-error"
              data-testid="settings-idle-seconds-error"
              role="alert"
              class="mt-1 block v-text-aux text-[var(--danger)]"
            >
              {{ msg.performance.idleSecondsInvalid }}
            </span>
          </div>
          <div class="settings-control">
            <input
              id="settings-idle-seconds"
              v-model.number="draft.performance.idleUnloadSeconds"
              type="number"
              min="0"
              step="30"
              data-testid="input-idle-seconds"
              class="settings-field v-text-body text-right tabular-nums"
              :aria-invalid="showIdleSecondsError ? 'true' : undefined"
              :aria-describedby="showIdleSecondsError ? 'settings-idle-seconds-error' : undefined"
            />
          </div>
        </div>

        <label class="settings-row settings-switch-row">
          <span class="settings-row__label">
            <span class="block v-text-body font-medium text-[var(--ink)]">{{ msg.performance.keepResident }}</span>
            <span class="block v-text-aux text-[var(--muted)]">
              {{ draft.general.keepModelsResident ? msg.performance.keepResidentOn : msg.performance.keepResidentOff }}
            </span>
          </span>
          <span class="settings-control settings-control--switch">
            <input
              v-model="draft.general.keepModelsResident"
              type="checkbox"
              class="settings-switch"
              data-testid="toggle-keep-resident"
            />
          </span>
        </label>
      </section>
      </div>

      <div
        v-if="activeTab === 'privacy'"
        id="settings-panel-privacy"
        role="tabpanel"
        aria-labelledby="settings-tab-privacy"
        data-testid="settings-panel-privacy"
        class="settings-panel space-y-4"
      >
      <!-- 隐私与数据安全 -->
      <section class="v-card settings-group p-5" :aria-label="msg.privacy.title">
        <div class="settings-group-head flex flex-wrap items-center justify-between gap-3">
          <h2
            tabindex="-1"
            data-settings-panel-heading
            class="flex items-center gap-2 v-text-title font-semibold text-[var(--ink)]"
          >
            <Shield class="h-4 w-4 shrink-0 text-[var(--green)]" aria-hidden="true" />
            {{ msg.privacy.title }}
          </h2>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <span class="block v-text-body font-medium text-[var(--ink)]">{{ msg.privacy.rawAudio }}</span>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.privacy.rawAudioDesc }}</span>
          </div>
          <div class="settings-control">
            <span class="settings-badge rounded-full bg-[var(--green-light)] px-3 py-1 v-text-aux font-medium text-[var(--green)]">
              {{ msg.privacy.neverSave }}
            </span>
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <span class="block v-text-body font-medium text-[var(--ink)]">{{ msg.privacy.telemetry }}</span>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.privacy.telemetryDesc }}</span>
          </div>
          <div class="settings-control">
            <span class="settings-badge rounded-full bg-[var(--green-light)] px-3 py-1 v-text-aux font-medium text-[var(--green)]">
              {{ msg.privacy.disabledBadge }}
            </span>
          </div>
        </div>

        <div class="settings-row">
          <div class="settings-row__label">
            <span class="block v-text-body font-medium text-[var(--ink)]">{{ msg.privacy.historyToggle }}</span>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.privacy.historyToggleDesc }}</span>
            <span class="mt-1 block v-text-aux text-[var(--muted)]">
              {{ prefStore.historyConfig.enabled ? msg.privacy.historyStateOn : msg.privacy.historyStateOff }}
            </span>
          </div>
          <div class="settings-control">
            <button
              type="button"
              class="v-btn v-btn-secondary settings-btn"
              data-testid="goto-history-btn"
              @click="gotoDictation('history')"
            >
              {{ msg.historyEntryBtn }}
            </button>
          </div>
        </div>

        <p class="border-t border-[var(--line)] pt-3 v-text-aux text-[var(--muted)]">
          {{ msg.privacy.tokenNote }}
        </p>
      </section>

      <!-- 系统权限（真实 TCC 状态） -->
      <section id="permissions" class="v-card settings-group p-5" data-testid="permissions-card">
        <div class="settings-group-head flex flex-wrap items-center justify-between gap-3">
          <h2 class="flex items-center gap-2 v-text-title font-semibold text-[var(--ink)]">
            {{ msg.permissions.title }}
          </h2>
          <button
            type="button"
            class="v-btn v-btn-secondary settings-btn"
            :disabled="prefStore.permissionsLoading"
            data-testid="refresh-permissions-btn"
            @click="prefStore.refreshPermissions()"
          >
            <RefreshCw class="h-4 w-4 shrink-0" aria-hidden="true" />
            {{ msg.permissions.refresh }}
          </button>
        </div>

        <div
          v-if="prefStore.permissionsError"
          class="mt-3 rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-4 py-3 v-text-aux text-[var(--danger)]"
        >
          {{ prefStore.permissionsError }}
        </div>

        <div
          v-for="row in permissionRows"
          :key="row.key"
          class="settings-row"
          :data-testid="`perm-row-${row.key}`"
        >
          <div class="settings-row__label">
            <span class="flex flex-wrap items-center gap-2">
              <span class="v-text-body font-medium text-[var(--ink)]">{{ row.label }}</span>
              <span
                class="settings-badge rounded-full px-2.5 py-0.5 v-text-aux font-medium"
                :class="permissionBadgeClass(row.status.state)"
                :data-testid="`perm-state-${row.key}`"
              >
                {{ msg.permissions.states[row.status.state] }}
              </span>
            </span>
            <span class="mt-1 block v-text-aux text-[var(--muted)]">{{ row.status.description }}</span>
          </div>
          <div class="settings-control">
            <button
              type="button"
              class="v-btn v-btn-secondary settings-btn"
              :data-testid="`perm-open-${row.key}`"
              @click="prefStore.openPermissionSettings(row.key)"
            >
              <ExternalLink class="h-4 w-4 shrink-0" aria-hidden="true" />
              {{ msg.permissions.openSettings }}
            </button>
          </div>
        </div>

        <p class="border-t border-[var(--line)] pt-3 v-text-aux text-[var(--muted)]" data-testid="settings-permission-note">
          {{
            locale === 'en'
              ? 'If status stays unchanged after granting, quit and reopen Voxkite.'
              : '授予后仍显示未授权时，请完全退出并重新打开 Voxkite。'
          }}
        </p>
      </section>

      <!-- 词典唯一深链入口（编辑在语音输入页；历史深链在上方隐私行，两者各保留唯一） -->
      <section class="v-card settings-group p-5" :aria-label="msg.dictionaryEntryTitle">
        <div class="settings-row">
          <div class="settings-row__label">
            <span class="block v-text-body font-medium text-[var(--ink)]">{{ msg.dictionaryEntryTitle }}</span>
            <span class="block v-text-aux text-[var(--muted)]">{{ msg.dictionaryEntryDesc }}</span>
          </div>
          <div class="settings-control">
            <button
              type="button"
              class="v-btn v-btn-secondary settings-btn"
              data-testid="settings-goto-dictionary-btn"
              @click="gotoDictation('dictionary')"
            >
              {{ msg.dictionaryEntryBtn }}
            </button>
          </div>
        </div>
      </section>
      </div>

    </div>

    <!-- B8 离开提醒（Esc 可继续编辑） -->
    <div
      v-if="leaveOpen"
      ref="leaveDialog"
      class="fixed inset-0 z-50 flex items-center justify-center bg-black/30 p-4"
      role="dialog"
      aria-modal="true"
      aria-labelledby="settings-leave-title"
      data-testid="settings-leave-modal"
      tabindex="-1"
      @keydown="handleLeaveKeydown"
    >
      <div class="v-card w-full max-w-md p-5 shadow-lg">
        <h3 id="settings-leave-title" class="v-text-title font-semibold text-[var(--ink)]">{{ msg.leaveTitle }}</h3>
        <p class="mt-2 v-text-aux text-[var(--muted)]">{{ msg.leaveDesc }}</p>
        <div class="mt-4 flex flex-wrap justify-end gap-2">
          <button
            type="button"
            class="v-btn v-btn-secondary settings-btn"
            data-testid="settings-leave-stay"
            @click="cancelLeave"
          >
            {{ msg.leaveStay }}
          </button>
          <button
            type="button"
            class="v-btn v-btn-danger settings-btn"
            data-testid="settings-leave-confirm"
            @click="confirmLeave"
          >
            {{ msg.leaveConfirm }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.settings-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  column-gap: 1.25rem;
  row-gap: 0.75rem;
  min-width: 0;
  padding-block: 0.85rem;
  border-top: 1px solid var(--line);
}

.settings-row__label {
  max-width: 760px;
  flex: 1 1 15rem;
  min-width: 0;
  overflow-wrap: anywhere;
}

.settings-control {
  flex: 1 1 13.5rem;
  max-width: 15rem;
  min-width: min(15rem, 100%);
  margin-left: auto;
  display: flex;
  align-items: center;
  justify-content: flex-end;
}

.settings-control .v-btn {
  width: 100%;
}

.settings-control--actions {
  max-width: 100%;
  gap: 0.5rem;
  flex-wrap: wrap;
}

.settings-control--actions .v-btn {
  width: auto;
  flex: 0 1 auto;
}

.settings-control--switch {
  justify-content: flex-end;
}

.settings-field {
  width: 100%;
  min-width: 0;
  height: 2.5rem;
  border: 1px solid var(--line);
  border-radius: var(--radius-control);
  background: var(--paper);
  color: var(--ink);
  padding-inline: 0.75rem;
  text-overflow: ellipsis;
}

.settings-switch-row {
  cursor: pointer;
  min-height: 2.5rem;
}

.settings-switch:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 2px;
}

.settings-btn {
  line-height: 1.4;
  min-height: 2.5rem;
  white-space: nowrap;
}

.settings-tab {
  /* 页签取正文字号档；窄窗允许中英文在按钮内换行，不竖排、不横溢 */
  white-space: normal;
  line-height: 1.35;
  text-align: center;
  overflow-wrap: break-word;
}

.settings-panel {
  /* 滚动定位到面板组首时为 sticky 页签头留出空间，不遮挡组首内容 */
  scroll-margin-top: 12rem;
}

@media (max-width: 1100px) {
  .settings-btn {
    white-space: normal;
  }
}

.settings-badge {
  white-space: nowrap;
}

.settings-endpoint {
  min-width: 0;
  overflow-wrap: anywhere;
}

.settings-sticky-header { padding-bottom:0; margin-bottom:0; }
.settings-sticky-header .settings-tabs { margin:0; }
.settings-tabs button svg { display:none; }
.settings-btn { min-height:2.18rem; }
.settings-group { padding:0; border:0; background:transparent; }
.settings-panel { padding-top:6px; }
.settings-panel .settings-group + .settings-group { margin-top:26px; }
.settings-row { min-height:3.75rem; padding-block:.78rem; }
.settings-group-head:not(.sr-only) { margin-bottom:12px; }
.settings-group-head h2,[data-testid=about-card] h2 { font-size:var(--text-body); }
.settings-control { flex:0 1 auto; min-width:min(9rem,100%); max-width:min(19rem,100%); }
.settings-field { font-size:.824rem; height:2.24rem; min-width:min(9rem,100%); }
[data-testid=about-card] { background:var(--surface); border-radius:14px; padding:16px 19px; }
[data-testid=about-card] > div:last-child { display:flex; gap:8px 18px; flex-wrap:wrap; }
</style>
