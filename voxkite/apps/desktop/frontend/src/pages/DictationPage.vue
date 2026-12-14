<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  AlertTriangle,
  BookOpen,
  CheckCircle2,
  ExternalLink,
  History,
  Keyboard,
  Mic,
  Shield,
  Sliders,
  Sparkles,
  Play,
  Square,
  X,
  Eye,
  EyeOff,
  RotateCcw
} from 'lucide-vue-next'
import AppProfilePanel from '@/components/AppProfilePanel.vue'
import DictionaryTable from '@/components/DictionaryTable.vue'
import HistoryPanel from '@/components/HistoryPanel.vue'
import LearningContextPanel from '@/components/LearningContextPanel.vue'
import FeatureModelSelect from '@/components/FeatureModelSelect.vue'
import ModeSelector from '@/components/ModeSelector.vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionTabs from '@/components/SectionTabs.vue'
import { needsPermission, useDictationPermissions } from '@/composables/useDictationPermissions'
import ShortcutRecorder from '@/components/ShortcutRecorder.vue'
import { dictationMessages } from '@/locales/dictation'
import { useDictationStore } from '@/stores/dictation'
import { usePreferenceStore } from '@/stores/preferences'
import { useRewriteStore } from '@/stores/rewrite'
import { useRuntimeStore } from '@/stores/runtime'
import type { PermissionKind } from '@/types/preferences'
import type { TextMode } from '@/types/rewrite'

type DictationTab = 'general' | 'dictionary' | 'history' | 'profiles' | 'learning'

const { locale } = useI18n()
const runtimeStore = useRuntimeStore()
const dictationStore = useDictationStore()
const rewriteStore = useRewriteStore()
const preferenceStore = usePreferenceStore()

const activeTab = ref<DictationTab>('general')
type DictationOption = 'hotkeys' | 'permissions' | 'mode' | 'hud'
const option = ref<DictationOption>('hotkeys')
const permissions = useDictationPermissions()
const pageRoot = ref<HTMLElement | null>(null)

const route = useRoute()

async function focusFromRoute(focus: unknown) {
  if (focus !== 'try' && focus !== 'shortcut') return
  await nextTick()
  const selector = focus === 'try' ? '[data-testid="trial-start-btn"]' : '[data-testid="ptt-change-btn"]'
  const el = pageRoot.value?.querySelector<HTMLElement>(selector)
  if (el) {
    el.focus()
    try {
      el.scrollIntoView({ block: 'center' })
    } catch {
      // jsdom 等环境下滚动不可用时忽略，聚焦本身已完成
    }
  }
}

watch(
  () => [route?.query.tab, route?.query.focus] as const,
  ([tab, focus]) => {
    activeTab.value =
      tab === 'dictionary' || tab === 'history' || tab === 'profiles' || tab === 'learning' ? tab : 'general'
    if (activeTab.value === 'general') {
      if (focus === 'shortcut') option.value = 'hotkeys'
      if (focus === 'permissions') option.value = 'permissions'
      void focusFromRoute(focus)
    }
  },
  { immediate: true }
)

const msg = computed(() =>
  locale.value.startsWith('en') ? dictationMessages.en : dictationMessages['zh-CN']
)

onMounted(() => {
  // 全局听写订阅由 AppShell 独占：本页只加载配置，绝不自建/切断全局订阅。
  void dictationStore.loadConfig()
  void rewriteStore.refreshCapabilities()
  void preferenceStore.refreshPermissions()
})

watch(activeTab, (tab) => {
  if (tab !== 'general') dictationStore.cleanupTrial()
}, { flush: 'sync' })

watch([activeTab, option], ([tab, selected]) => {
  if ((tab !== 'general' || selected !== 'hud') && dictationStore.previewVisible) {
    void dictationStore.hideHudPreview()
  }
})

onUnmounted(() => {
  if (dictationStore.previewVisible) void dictationStore.hideHudPreview()
  // 只清理页内试用会话；不取消订阅全局听写事件（切页不可断开）。
  dictationStore.cleanupTrial()
})

function handleModeChange(mode: TextMode) {
  void dictationStore.updateMode(mode)
}

function handleHotkeyInput() {
  dictationStore.validateConflictsLocally()
}

function handlePttHotkey(value: string) {
  dictationStore.hotkey.pttHotkey = value
  handleHotkeyInput()
}

function handleToggleHotkey(value: string) {
  dictationStore.hotkey.toggleHotkey = value
  handleHotkeyInput()
}

async function handleSaveHotkeys() {
  await dictationStore.saveHotkeyConfig()
}

async function handleOpenPermission(kind: PermissionKind) {
  await preferenceStore.openPermissionSettings(kind)
}

const permissionItems = computed(() => {
  const perms = permissions.value
  if (!perms) return []
  return [
    { kind: 'microphone' as PermissionKind, label: msg.value.permissionSection.mic, status: perms.microphone },
    { kind: 'accessibility' as PermissionKind, label: msg.value.permissionSection.accessibility, status: perms.accessibility },
    { kind: 'input_monitoring' as PermissionKind, label: msg.value.permissionSection.inputMonitoring, status: perms.inputMonitoring }
  ]
})

const missingPermissions = computed(() => permissionItems.value.filter(i => needsPermission(i.status)))
const options = computed(() => [
  { id: 'hotkeys', label: msg.value.hotkeySection.title },
  { id: 'permissions', label: msg.value.permissionSection.title, notice: missingPermissions.value.length ? String(missingPermissions.value.length) : '' },
  { id: 'mode', label: msg.value.options.mode },
  { id: 'hud', label: msg.value.options.hud }
] as const)

const hasBlockingConflict = computed(() =>
  dictationStore.conflicts.some((c) => c.severity === 'error')
)

const isModelMissing = computed(() => runtimeStore.snapshot.capabilities.asr.status === 'missing')

const trialErrorText = computed(() => {
  switch (dictationStore.trialErrorCode) {
    case 'busy':
      return msg.value.trial.busy
    case 'microphone':
      return msg.value.trial.microphone
    case 'model':
      return msg.value.trial.model
    case 'failed':
      return dictationStore.trialError
        ? `${msg.value.trial.failed}: ${dictationStore.trialError}`
        : msg.value.trial.failed
    default:
      return dictationStore.trialError ?? ''
  }
})

const trialStatusText = computed(() => {
  if (dictationStore.trialState === 'recording') return msg.value.trial.recording
  if (dictationStore.trialState === 'finalizing') return msg.value.trial.finalizing
  return ''
})

function tabClass(tab: DictationTab) {
  return activeTab.value === tab
    ? 'bg-[var(--accent-light)] text-[var(--accent)] font-semibold'
    : 'text-[var(--muted)] hover:bg-[var(--paper)] hover:text-[var(--ink)]'
}
</script>

<template>
  <div ref="pageRoot" class="space-y-3">
    <PageHeader :title="msg.title" :subtitle="msg.subtitle" />

    <div class="flex flex-wrap items-center gap-2 border-b border-[var(--line)] pb-2" role="tablist">
      <button
        type="button"
        role="tab"
        data-testid="tab-general"
        :aria-selected="activeTab === 'general'"
        class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors"
        :class="tabClass('general')"
        @click="activeTab = 'general'"
      >
        <Sliders class="h-3.5 w-3.5" />
        {{ msg.tabs.general }}
      </button>
      <button
        type="button"
        role="tab"
        data-testid="tab-dictionary"
        :aria-selected="activeTab === 'dictionary'"
        class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors"
        :class="tabClass('dictionary')"
        @click="activeTab = 'dictionary'"
      >
        <BookOpen class="h-3.5 w-3.5" />
        {{ msg.tabs.dictionary }}
      </button>
      <button
        type="button"
        role="tab"
        data-testid="tab-history"
        :aria-selected="activeTab === 'history'"
        class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors"
        :class="tabClass('history')"
        @click="activeTab = 'history'"
      >
        <History class="h-3.5 w-3.5" />
        {{ msg.tabs.history }}
      </button>
      <button
        type="button"
        role="tab"
        data-testid="tab-profiles"
        :aria-selected="activeTab === 'profiles'"
        class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors"
        :class="tabClass('profiles')"
        @click="activeTab = 'profiles'"
      >
        <Sliders class="h-3.5 w-3.5" />
        {{ msg.tabs.profiles }}
      </button>
      <button
        type="button"
        role="tab"
        data-testid="tab-learning"
        :aria-selected="activeTab === 'learning'"
        class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-medium transition-colors"
        :class="tabClass('learning')"
        @click="activeTab = 'learning'"
      >
        <Sparkles class="h-3.5 w-3.5" />
        {{ msg.tabs.learning }}
      </button>
    </div>

    <div v-if="activeTab === 'general'" class="space-y-3">
      <!-- Keep the independent trial mounted across all four settings panels. -->
      <section class="v-card space-y-3 p-4" :aria-label="msg.trial.title">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h2 class="flex items-center gap-2 text-sm font-semibold text-[var(--ink)]">
              <Mic class="h-4 w-4 text-[var(--accent)]" />
              {{ msg.trial.title }}
            </h2>
            <p class="mt-1 text-xs text-[var(--muted)]">{{ msg.trial.desc }}</p>
          </div>
          <FeatureModelSelect kind="dictationModel" :disabled="dictationStore.isActive || dictationStore.trialActive" />
        </div>

        <div
          v-if="isModelMissing"
          data-testid="trial-model-missing"
          class="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-[var(--warn-line)] bg-[var(--warn-light)] px-3 py-2 text-xs text-[var(--warn)]"
        >
          <span>{{ msg.trial.model }}</span>
        </div>

        <div class="flex flex-wrap items-center gap-2">
          <button
            v-if="!dictationStore.trialActive"
            type="button"
            data-testid="trial-start-btn"
            :disabled="dictationStore.isActive || dictationStore.shortcutCaptureActive"
            class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-[var(--accent)] px-4 py-1.5 text-xs font-medium text-[var(--on-accent)] hover:bg-[var(--accent-hover)] disabled:opacity-50"
            @click="dictationStore.startTrial()"
          >
            <Play class="h-3.5 w-3.5" />
            {{ msg.trial.start }}
          </button>
          <template v-else>
            <button
              type="button"
              data-testid="trial-stop-btn"
              :disabled="dictationStore.trialState !== 'recording'"
              class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-[var(--accent)] px-4 py-1.5 text-xs font-medium text-[var(--on-accent)] hover:opacity-90 disabled:opacity-50"
              @click="dictationStore.stopTrial()"
            >
              <Square class="h-3.5 w-3.5" />
              {{ msg.trial.stop }}
            </button>
            <button
              type="button"
              data-testid="trial-cancel-btn"
              class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-[var(--line)] px-3 py-1.5 text-xs font-medium text-[var(--ink)] hover:bg-[var(--bg)]"
              @click="dictationStore.cancelTrial()"
            >
              <X class="h-3.5 w-3.5" />
              {{ msg.trial.cancel }}
            </button>
          </template>
          <button
            v-if="dictationStore.trialState === 'error'"
            type="button"
            data-testid="trial-retry-btn"
            class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-[var(--line)] px-3 py-1.5 text-xs font-medium text-[var(--ink)] hover:bg-[var(--bg)]"
            @click="dictationStore.startTrial()"
          >
            <RotateCcw class="h-3.5 w-3.5" />
            {{ msg.trial.retry }}
          </button>
          <span v-if="trialStatusText" class="text-xs text-[var(--accent)]" role="status">{{ trialStatusText }}</span>
        </div>

        <p v-if="trialErrorText" data-testid="trial-error" class="text-xs text-[var(--danger)]" role="alert">
          {{ trialErrorText }}
        </p>

        <div
          data-testid="trial-result"
          class="min-h-[3rem] max-h-32 overflow-y-auto whitespace-pre-wrap rounded-lg border border-[var(--line)] bg-[var(--bg)] px-4 py-3 text-sm text-[var(--ink)]"
          aria-live="polite"
        >
          <span v-if="dictationStore.trialText">{{ dictationStore.trialText }}</span>
          <span v-else-if="dictationStore.trialPartial" class="text-[var(--muted)]">{{ dictationStore.trialPartial }}</span>
          <span v-else class="text-[var(--muted)]">{{ msg.trial.empty }}</span>
        </div>
      </section>

      <SectionTabs prefix="dictation-subtab" :label="msg.tabs.general" :items="options" :active="option"
        @choose="option = $event" />
      <div id="dictation-subtab-panel" role="tabpanel" :aria-labelledby="'dictation-subtab-' + option">
        <section v-if="option === 'hotkeys'" class="v-card space-y-3 p-4" :aria-label="msg.hotkeySection.title">
          <div class="flex flex-wrap items-start justify-between gap-4">
            <div>
              <h2 class="flex items-center gap-2 text-sm font-semibold text-[var(--ink)]">
                <Keyboard class="h-4 w-4 text-[var(--accent)]" />
                {{ msg.hotkeySection.title }}
              </h2>
              <p class="mt-1 text-xs text-[var(--muted)]">{{ msg.hotkeySection.desc }}</p>
            </div>
            <label class="inline-flex cursor-pointer items-center gap-2 text-xs text-[var(--ink)]">
              <input
                v-model="dictationStore.showHud"
                type="checkbox"
                class="rounded border-[var(--line)] accent-[var(--accent)]"
              />
              {{ msg.hotkeySection.showHudLabel }}
            </label>
          </div>

          <div class="grid gap-4 md:grid-cols-2">
            <div class="space-y-2 rounded-lg border border-[var(--line)] bg-[var(--bg)] p-3.5">
              <div class="flex items-center justify-between">
                <span class="text-xs font-medium text-[var(--ink)]">{{ msg.hotkeySection.pttLabel }}</span>
                <input
                  v-model="dictationStore.hotkey.pttEnabled"
                  type="checkbox"
                  class="accent-[var(--accent)]"
                  :aria-label="msg.hotkeySection.pttLabel"
                  @change="handleHotkeyInput"
                />
              </div>
              <ShortcutRecorder
                field="ptt"
                :label="msg.hotkeySection.pttLabel"
                :model-value="dictationStore.hotkey.pttHotkey"
                default-value="RightOption"
                :disabled="!dictationStore.hotkey.pttEnabled"
                :other-value="dictationStore.hotkey.toggleHotkey"
                :other-enabled="dictationStore.hotkey.toggleEnabled"
                :other-label="msg.hotkeySection.toggleLabel"
                @update:model-value="handlePttHotkey"
              />
            </div>

            <div class="space-y-2 rounded-lg border border-[var(--line)] bg-[var(--bg)] p-3.5">
              <div class="flex items-center justify-between">
                <span class="text-xs font-medium text-[var(--ink)]">{{ msg.hotkeySection.toggleLabel }}</span>
                <input
                  v-model="dictationStore.hotkey.toggleEnabled"
                  type="checkbox"
                  class="accent-[var(--accent)]"
                  :aria-label="msg.hotkeySection.toggleLabel"
                  @change="handleHotkeyInput"
                />
              </div>
              <ShortcutRecorder
                field="toggle"
                :label="msg.hotkeySection.toggleLabel"
                :model-value="dictationStore.hotkey.toggleHotkey"
                default-value="Option+Space"
                :disabled="!dictationStore.hotkey.toggleEnabled"
                :other-value="dictationStore.hotkey.pttHotkey"
                :other-enabled="dictationStore.hotkey.pttEnabled"
                :other-label="msg.hotkeySection.pttLabel"
                @update:model-value="handleToggleHotkey"
              />
            </div>
          </div>

          <div v-if="dictationStore.conflicts.length > 0" data-testid="hotkey-conflicts" class="space-y-1.5">
            <div
              v-for="(cf, idx) in dictationStore.conflicts"
              :key="idx"
              class="flex items-center gap-2 rounded-md border px-3 py-2 text-xs"
              :class="
                cf.severity === 'error'
                  ? 'border-[var(--danger)]/30 bg-[var(--danger-light)] text-[var(--danger)]'
                  : 'border-[var(--warn)]/30 bg-[var(--warn-light)] text-[var(--warn)]'
              "
            >
              <AlertTriangle class="h-3.5 w-3.5 shrink-0" />
              <span>{{ msg.hotkeySection.conflictPrefix }}{{ cf.message }}</span>
            </div>
          </div>

          <div class="flex flex-wrap items-center justify-between gap-3">
            <p v-if="dictationStore.saveWarning" class="text-xs text-[var(--warn)]" role="status">
              {{ dictationStore.saveWarning }}
            </p>
            <p v-else-if="dictationStore.saveSuccess" class="flex items-center gap-1.5 text-xs text-[var(--green)]">
              <CheckCircle2 class="h-3.5 w-3.5" />
              {{ msg.hotkeySection.savedTip }}
            </p>
            <p v-else-if="dictationStore.error" class="text-xs text-[var(--danger)]">
              {{ dictationStore.error }}
            </p>
            <span v-else />
            <button
              type="button"
              data-testid="save-hotkey-btn"
              :disabled="dictationStore.saving || hasBlockingConflict"
              class="cursor-pointer rounded-lg bg-[var(--accent)] px-4 py-1.5 text-xs font-medium text-[var(--on-accent)] hover:bg-[var(--accent-hover)] disabled:opacity-50"
              @click="handleSaveHotkeys"
            >
              {{ dictationStore.saving ? msg.hotkeySection.saving : msg.hotkeySection.saveBtn }}
            </button>
          </div>
        </section>

        <section v-else-if="option === 'permissions'" class="v-card p-4" :aria-label="msg.permissionSection.title">
          <div class="flex flex-wrap items-center justify-between gap-3">
            <h2 class="flex flex-wrap items-center gap-2 text-sm font-semibold text-[var(--ink)]">
              <Shield class="h-4 w-4 text-[var(--accent)]" />
              {{ msg.permissionSection.title }}
              <span v-if="permissionItems.length && permissionItems.every(i => i.status.granted)"
                class="text-xs font-normal text-[var(--green)]">{{ msg.permissionSection.allGranted }}</span>
              <span v-else-if="!permissionItems.length" class="text-xs font-normal text-[var(--muted)]">{{ msg.options.unknown }}</span>
            </h2>
            <button type="button" class="v-btn v-btn-secondary" :disabled="preferenceStore.permissionsLoading"
              @click="preferenceStore.refreshPermissions()">{{ msg.options.refresh }}</button>
          </div>
          <p class="mt-2 text-xs text-[var(--muted)]">{{ msg.permissionSection.desc }}</p>
          <div class="mt-3 grid gap-3 md:grid-cols-3">
            <div
              v-for="item in permissionItems"
              :key="item.kind"
              class="flex flex-col justify-between rounded-lg border border-[var(--line)] bg-[var(--bg)] p-3"
            >
              <div class="flex items-center justify-between gap-2">
                <span class="text-xs font-medium text-[var(--ink)]">{{ item.label }}</span>
                <span
                  class="rounded px-1.5 py-0.5 text-xs font-medium"
                  :class="item.status.granted ? 'bg-[var(--green-light)] text-[var(--green)]' : 'bg-[var(--warn-light)] text-[var(--warn)]'"
                >
                  {{ item.status.granted ? msg.permissionSection.granted : needsPermission(item.status) ? msg.permissionSection.denied : msg.options.unknown }}
                </span>
              </div>
              <button
                v-if="needsPermission(item.status)"
                type="button"
                class="mt-2.5 inline-flex cursor-pointer items-center gap-1 text-xs font-medium text-[var(--accent)] hover:underline"
                @click="handleOpenPermission(item.kind)"
              >
                <ExternalLink class="h-3 w-3" />
                {{ msg.permissionSection.openSettings }}
              </button>
            </div>
          </div>
        </section>

        <section v-else-if="option === 'mode'" class="v-card space-y-2 p-4">
          <h2 class="v-text-body font-semibold text-[var(--ink)]">{{ msg.modeSection.title }}</h2>
          <div>
            <p class="mt-1 text-xs text-[var(--muted)]">{{ msg.modeSection.desc }}</p>
          </div>
          <ModeSelector
            :model-value="(dictationStore.textMode as TextMode)"
            :llm-available="rewriteStore.capabilities.llmAvailable"
            :llm-status="rewriteStore.capabilities.llmStatus"
            :llm-model-id="rewriteStore.capabilities.llmModelId"
            compact
            @update:model-value="handleModeChange"
          />
          <p v-if="dictationStore.error" role="alert" class="text-xs text-[var(--danger)]">{{ dictationStore.error }}</p>
        </section>

        <section v-else class="v-card flex flex-wrap items-center justify-between gap-3 p-4" :aria-label="msg.hudPreview.title">
          <div>
            <h2 class="flex items-center gap-2 text-sm font-semibold text-[var(--ink)]">
              <Mic class="h-4 w-4 text-[var(--accent)]" />
              {{ msg.hudPreview.title }}
            </h2>
            <p class="mt-1 text-xs text-[var(--muted)]">{{ msg.hudPreview.desc }}</p>
          </div>
          <button
            v-if="!dictationStore.previewVisible"
            :disabled="dictationStore.isActive || dictationStore.trialActive"
            type="button"
            data-testid="hud-preview-btn"
            class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-[var(--line)] px-3 py-1.5 text-xs font-medium text-[var(--ink)] hover:bg-[var(--bg)]"
            @click="dictationStore.previewHudState('recording')"
          >
            <Eye class="h-3.5 w-3.5" />
            {{ msg.hudPreview.previewBtn }}
          </button>
          <button
            v-else
            type="button"
            data-testid="hud-preview-hide-btn"
            class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg border border-[var(--line)] px-3 py-1.5 text-xs font-medium text-[var(--ink)] hover:bg-[var(--bg)]"
            @click="dictationStore.hideHudPreview()"
          >
            <EyeOff class="h-3.5 w-3.5" />
            {{ msg.hudPreview.hidePreview }}
          </button>
          <div class="grid w-full grid-cols-2 gap-2 lg:grid-cols-4" role="group" :aria-label="msg.hudPreview.title">
            <button v-for="(name, style) in msg.hudPreview.styles" :key="style"
              type="button" :data-style="style" :aria-pressed="dictationStore.hudStyle === style"
              :disabled="dictationStore.styleBusy"
              class="hud-option" @click="dictationStore.selectHudStyle(style)">
              <span aria-hidden="true" class="hud-sample">
                <i v-for="h in [5, 10, 16, 9, 13, 6]" :key="h" :style="{height: h + 'px'}" />
              </span>
              {{ name }}
            </button>
          </div>
          <p v-if="dictationStore.styleFailed" role="alert" class="text-sm text-[var(--danger)]">{{ msg.hudPreview.failed }}</p>
        </section>
      </div>
    </div>

    <DictionaryTable v-else-if="activeTab === 'dictionary'" />
    <HistoryPanel v-else-if="activeTab === 'history'" />
    <AppProfilePanel v-else-if="activeTab === 'profiles'" />
    <LearningContextPanel v-else-if="activeTab === 'learning'" />
  </div>
</template>

<style scoped>
.hud-option {
  border: 1px solid var(--line);
  border-radius: .75rem;
  padding: .8rem .3rem .55rem;
  color: var(--ink);
  background: var(--bg);
  font-size: .85rem;
  cursor: pointer;
}
.hud-option:hover, .hud-option:focus-visible { border-color: var(--accent); }
.hud-option[aria-pressed=true] {
  border-color: var(--accent);
  box-shadow: inset 0 0 0 1px var(--accent);
  color: var(--accent);
  font-weight: 600;
}
.hud-sample {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 3px;
  margin: 0 auto .6rem;
  width: min(90%, 84px);
  height: 32px;
  border-radius: 9px;
  background: #1e222b;
  color: #82b3ff;
  box-shadow: 0 3px 9px #10182720;
}
.hud-sample i { background: currentColor; width: 3px; border-radius: 3px; }
[data-style=capsule] .hud-sample { background: #101217; border-radius: 20px; width: min(90%, 68px); }
[data-style=frost] .hud-sample { background: #ffffffec; color: #2458d6; }
[data-style=blue] .hud-sample { background: linear-gradient(115deg, #18378c, #2458d6); color: white; }
</style>
