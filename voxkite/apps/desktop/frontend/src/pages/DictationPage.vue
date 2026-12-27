<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  ExternalLink,
  Keyboard,
  Mic,
  Shield,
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
import RewriteModelHint from '@/components/RewriteModelHint.vue'
import SectionTabs from '@/components/SectionTabs.vue'
import { needsPermission, useDictationPermissions } from '@/composables/useDictationPermissions'
import ShortcutRecorder from '@/components/ShortcutRecorder.vue'
import VoiceCommandsPanel from '@/components/VoiceCommandsPanel.vue'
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
type DictationOption = 'hotkeys' | 'permissions' | 'mode' | 'hud' | 'voice'
const option = ref<DictationOption>('hotkeys')
const permissions = useDictationPermissions()
const pageRoot = ref<HTMLElement | null>(null)

const route = useRoute()
const router = useRouter()

function openDictionaryTab() {
  activeTab.value = 'dictionary'
  if (router && route?.query.tab !== 'dictionary') {
    void router.replace('/dictation?tab=dictionary')
  }
}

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
      if (focus === 'mode') option.value = 'mode'
      if (focus === 'voice') option.value = 'voice'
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
  { id: 'hud', label: msg.value.options.hud },
  { id: 'voice', label: msg.value.voiceCommands.title }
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

const sections = computed(() => (Object.keys(msg.value.tabs) as DictationTab[]).map(id => ({ id, label: msg.value.tabs[id] })))
const en = computed(() => locale.value.startsWith('en'))
const permissionHelp = computed(() => ({
  microphone: en.value ? 'Listen while you speak.' : '用于听到你说话。',
  accessibility: en.value ? 'Type into other apps.' : '用于把文字输入到其他应用。',
  input_monitoring: en.value ? 'Recognize shortcuts in other apps.' : '用于识别你在其他应用按下的快捷键。'
}))
</script>

<template>
  <div ref="pageRoot">
    <PageHeader :title="msg.title" :subtitle="msg.subtitle" />
    <SectionTabs prefix="tab" :label="msg.title" :items="sections" :active="activeTab" @choose="activeTab = $event" />
    <div id="tab-panel" role="tabpanel" :aria-labelledby="'tab-' + activeTab">
    <div v-if="activeTab === 'general'">
      <section class="trial" :aria-label="msg.trial.title">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <h2 class="text-sm font-medium text-[var(--muted)]">
            {{ dictationStore.trialText ? (en ? 'Your test' : '试说结果') : msg.trial.title }}
          </h2>
          <FeatureModelSelect kind="dictationModel" :disabled="dictationStore.isActive || dictationStore.trialActive" />
        </div>
        <div class="sample" data-testid="trial-result" aria-live="polite">
          {{ dictationStore.trialText || dictationStore.trialPartial || trialStatusText ||
            (dictationStore.trialState === 'completed' ? (en ? 'No speech detected. Try again?' : '没听到清楚的语音，再试一次？') : msg.trial.empty) }}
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
            v-if="!dictationStore.trialActive && dictationStore.trialState !== 'error'"
            type="button"
            data-testid="trial-start-btn"
            :disabled="dictationStore.isActive || dictationStore.shortcutCaptureActive"
            class="inline-flex cursor-pointer items-center gap-1.5 rounded-lg bg-[var(--accent)] px-4 py-1.5 text-xs font-medium text-[var(--on-accent)] hover:bg-[var(--accent-hover)] disabled:opacity-50"
            @click="dictationStore.startTrial()"
          >
            <Mic :size="17" />
            {{ dictationStore.trialState === 'completed' ? msg.trial.retry : msg.trial.start }}
          </button>
          <template v-else-if="dictationStore.trialActive">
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
          <span class="text-xs text-[var(--muted)]">{{ msg.trial.desc }}</span>
        </div>

        <p v-if="trialErrorText" data-testid="trial-error" class="text-xs text-[var(--danger)]" role="alert">
          {{ trialErrorText }}
        </p>

      </section>

      <SectionTabs prefix="dictation-subtab" :label="msg.tabs.general" :items="options" :active="option"
        @choose="option = $event" />
      <div id="dictation-subtab-panel" role="tabpanel" :aria-labelledby="'dictation-subtab-' + option">
        <section v-if="option === 'hotkeys'" :aria-label="msg.hotkeySection.title">
          <div class="pref-row">
            <span class="text-sm font-medium">{{ msg.hotkeySection.pttLabel }}</span>
            <ShortcutRecorder field="ptt" :label="msg.hotkeySection.pttLabel"
              :model-value="dictationStore.hotkey.pttHotkey" default-value="RightOption"
              :disabled="!dictationStore.hotkey.pttEnabled"
              :other-value="dictationStore.hotkey.toggleHotkey" :other-enabled="dictationStore.hotkey.toggleEnabled"
              :other-label="msg.hotkeySection.toggleLabel" @update:model-value="handlePttHotkey" />
            <input v-model="dictationStore.hotkey.pttEnabled" type="checkbox" class="v-switch"
              :aria-label="msg.hotkeySection.pttLabel" @change="handleHotkeyInput" />
          </div>
          <div class="pref-row">
            <span class="text-sm font-medium">{{ msg.hotkeySection.toggleLabel }}</span>
            <ShortcutRecorder field="toggle" :label="msg.hotkeySection.toggleLabel"
              :model-value="dictationStore.hotkey.toggleHotkey" default-value="Option+Space"
              :disabled="!dictationStore.hotkey.toggleEnabled"
              :other-value="dictationStore.hotkey.pttHotkey" :other-enabled="dictationStore.hotkey.pttEnabled"
              :other-label="msg.hotkeySection.pttLabel" @update:model-value="handleToggleHotkey" />
            <input v-model="dictationStore.hotkey.toggleEnabled" type="checkbox" class="v-switch"
              :aria-label="msg.hotkeySection.toggleLabel" @change="handleHotkeyInput" />
          </div>
          <label class="pref-row">
            <span class="text-sm font-medium">{{ msg.hotkeySection.showHudLabel }}</span>
            <input v-model="dictationStore.showHud" type="checkbox" class="v-switch" />
          </label>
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
              {{ permissions?.inputMonitoring.state === 'denied' ? msg.hotkeySection.savedInactiveTip :
                (en ? 'Shortcut saved but not active. Check permissions and retry.' : '快捷键已保存，但暂未生效。检查权限后重试。') }}
            </p>
            <p v-else-if="dictationStore.saveSuccess" class="flex items-center gap-1.5 text-xs text-[var(--green)]">
              <CheckCircle2 class="h-3.5 w-3.5" />
              {{ msg.hotkeySection.savedTip }}
            </p>
            <p v-else-if="dictationStore.error" class="text-xs text-[var(--danger)]">
              {{ dictationStore.error }}
            </p>
            <span v-else class="text-xs text-[var(--muted)]">{{ msg.hotkeySection.desc }}</span>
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

        <section v-else-if="option === 'permissions'" :aria-label="msg.permissionSection.title">
          <div v-for="item in permissionItems" :key="item.kind" class="pref-row">
            <div>
              <h3 class="text-sm font-medium">{{ item.label }}</h3>
              <p class="mt-1 text-xs text-[var(--muted)]">{{ permissionHelp[item.kind] }}</p>
            </div>
            <span class="text-xs" :class="item.status.granted ? 'text-[var(--green)]' : 'text-[var(--muted)]'">
              {{ item.status.granted ? msg.permissionSection.granted
                : item.status.state === 'restricted' ? (en ? 'Restricted' : '受限制')
                : item.status.state === 'not_determined' ? (en ? 'Not requested' : '尚未请求')
                : item.status.state === 'denied' ? msg.permissionSection.denied : msg.options.unknown }}
            </span>
            <button v-if="needsPermission(item.status)" type="button" class="v-btn bg-[var(--accent-light)] text-[var(--accent)]"
              @click="handleOpenPermission(item.kind)">
              <ExternalLink :size="15"/>{{ msg.permissionSection.openSettings }}
            </button>
          </div>
          <div class="flex items-center justify-between gap-3">
            <p class="text-xs text-[var(--muted)]" role="status">
              {{ permissionItems.length && permissionItems.every(i => i.status.granted) ? msg.permissionSection.allGranted
                : !permissionItems.length ? msg.options.unknown : '' }}
            </p>
            <button type="button" class="v-btn v-btn-secondary" :disabled="preferenceStore.permissionsLoading"
              @click="preferenceStore.refreshPermissions()">{{ msg.options.refresh }}</button>
          </div>
        </section>

        <section v-else-if="option === 'mode'" class="space-y-3 pt-3">
          <h2 class="v-text-body font-semibold text-[var(--ink)]">{{ msg.modeSection.title }}</h2>
          <div>
            <p class="mt-1 text-xs text-[var(--muted)]" data-testid="dictation-mode-desc">{{ msg.modeSection.desc }}</p>
          </div>
          <ModeSelector
            :model-value="(dictationStore.textMode as TextMode)"
            :llm-available="rewriteStore.capabilities.llmAvailable"
            :llm-status="rewriteStore.capabilities.llmStatus"
            :llm-model-id="rewriteStore.capabilities.llmModelId"
            :disabled="dictationStore.modeSaving"
            compact
            @update:model-value="handleModeChange"
          />
          <RewriteModelHint
            v-if="dictationStore.textMode === 'smart' || dictationStore.textMode === 'rewrite'"
          />
          <p v-if="dictationStore.error" role="alert" class="text-xs text-[var(--danger)]">{{ dictationStore.error }}</p>
        </section>

        <VoiceCommandsPanel v-else-if="option === 'voice'" @open-hotkeys="option = 'hotkeys'" />

        <section v-else class="flex flex-wrap items-center justify-between gap-4 pt-3" :aria-label="msg.hudPreview.title">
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
          <div class="grid w-full grid-cols-2 gap-3 lg:grid-cols-4" role="group" :aria-label="msg.hudPreview.title">
            <button v-for="(name, style) in msg.hudPreview.styles" :key="style"
              type="button" :data-style="style" :aria-pressed="dictationStore.hudStyle === style"
              :disabled="dictationStore.styleBusy"
              class="hud-option" @click="dictationStore.selectHudStyle(style)">
              <Check v-if="dictationStore.hudStyle === style" class="absolute right-3 top-3 rounded-full bg-[var(--solid)] p-0.5 text-white" :size="19" aria-hidden="true" />
              <span aria-hidden="true" class="hud-sample">
                <i v-for="h in [6, 13, 23, 10, 30, 18, 12, 21, 7]" :key="h" :style="{height: h + 'px'}" />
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
    <LearningContextPanel v-else-if="activeTab === 'learning'" @open-dictionary="openDictionaryTab" />
    </div>
  </div>
</template>

<style scoped>
.trial {
  position:relative; isolation:isolate; padding:21px 26px; margin-bottom:26px; overflow:hidden;
  border-radius:19px; box-shadow:inset 0 0 0 1px var(--trial-line);
  background:var(--trial-bg);
}
.trial::before {
  content:""; position:absolute; z-index:-1; bottom:-20px; right:-15px; width:45%; height:160px;
  background:url('@/assets/silk-trial.webp') center / 100% 100% no-repeat;
  opacity:var(--trial-ribbon); mask-image:linear-gradient(to right,transparent,#000 42%); pointer-events:none;
}
.trial :deep(label) { font-size:var(--text-aux); color:var(--muted); gap:6px; }
.trial :deep(select) { background:transparent; border:0; max-width: min(15rem,42vw); padding:4px; font-size:inherit; }
.trial button { border-radius:22px; min-height:39px; padding-inline:19px; font-size:.84rem; }
.trial button[data-testid="trial-start-btn"], .trial button[data-testid="trial-stop-btn"] { background:var(--solid); color:white; }
.sample { max-width:60%; max-height:10rem; overflow:auto; white-space:pre-wrap; margin:21px 0 24px; font-size:1.18rem; font-weight:550; }
#dictation-subtab-panel { margin-top:12px; }
.pref-row { padding:19px 0; display:flex; gap:18px; align-items:center; flex-wrap:wrap; border-bottom:1px solid var(--line); }
.pref-row > :first-child { flex:1 1 185px; }
.pref-row > :nth-child(2) { max-width:100%; }
.pref-row:has(+ div:not(.pref-row)) { margin-bottom:16px; }
@container (max-width:40rem) {
  .trial { padding:16px; }
  .trial::before { opacity:.2; }
  .sample { max-width:100%; }
  .pref-row { gap:12px; }
}
.hud-option {
  position:relative; min-height:153px;
  border: 1px solid var(--line);
  border-radius: .75rem;
  padding: .8rem .3rem .55rem;
  color: var(--ink);
  background: var(--surface);
  font-size: .85rem;
  cursor: pointer;
}
.hud-option:hover, .hud-option:focus-visible { border-color: var(--accent); }
.hud-option[aria-pressed=true] {
  border-color: var(--accent);
  background:var(--accent-light);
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
  width: min(90%, 104px);
  height:48px;
  border-radius: 9px;
  background: #1e222b;
  color: #82b3ff;
  box-shadow: 0 3px 9px #10182720;
}
.hud-sample i { background: currentColor; width: 3px; border-radius: 3px; }
[data-style=capsule] .hud-sample { background: #101217; border-radius: 26px; width: min(90%, 104px); }
[data-style=frost] .hud-sample { background: #ffffffec; color: #2458d6; }
[data-style=blue] .hud-sample { background: linear-gradient(115deg, #18378c, #2458d6); color: white; }
</style>
