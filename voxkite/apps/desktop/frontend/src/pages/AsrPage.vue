<script setup lang="ts">
import { usePreferenceStore } from '@/stores/preferences'
import { computed, nextTick, onMounted, onUnmounted, ref } from 'vue'
import { asrMessages } from '@/locales/asr'
import { onBeforeRouteLeave, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  Captions,
  AlertCircle,
  Loader2,
  Mic,
  RotateCcw,
  Square,
  X
} from 'lucide-vue-next'
import BatchTranscriptionPanel from '@/components/BatchTranscriptionPanel.vue'
import CaptionStylePanel from '@/components/CaptionStylePanel.vue'
import DevicePicker from '@/components/DevicePicker.vue'
import PageHeader from '@/components/PageHeader.vue'
import SectionTabs from '@/components/SectionTabs.vue'
import StatusIndicator from '@/components/StatusIndicator.vue'
import TranscriptView from '@/components/TranscriptView.vue'
import WaveformView from '@/components/WaveformView.vue'
import { useModelsStore } from '@/stores/models'
import { useRuntimeStore } from '@/stores/runtime'
import {
  isOfflineAsrModel, isSelectableInstalledModel, isStreamingAsrModel, snapshotOfflineModels,
  useSpeechStore, ZIPFORMER_STREAMING_MODEL_ID
} from '@/stores/speech'
import type { SpeechMode } from '@/types/speech'

const { t, locale } = useI18n()
const asrMsg = computed(() => (locale.value === 'en' ? asrMessages.en : asrMessages['zh-CN']))
const router = useRouter()
const preferenceStore = usePreferenceStore()
const runtimeStore = useRuntimeStore()
const modelsStore = useModelsStore()
const speechStore = useSpeechStore()

const modes = computed<Array<{ value: SpeechMode; label: string }>>(() => [
  { value: 'raw', label: asrMsg.value.modeRaw },
  { value: 'fast', label: asrMsg.value.modeFast },
  { value: 'smart', label: asrMsg.value.modeSmart },
  { value: 'rewrite', label: asrMsg.value.modeRewrite }
])

type AsrTab = 'realtime' | 'batch' | 'settings'
const tabs = computed(() => [
  { id: 'realtime', label: asrMsg.value.tabRealtime },
  { id: 'batch', label: asrMsg.value.tabBatch },
  { id: 'settings', label: asrMsg.value.tabSettings }
] as const)
// Settings is a view, not a third transcription session or a service protocol value.
const settingsOpen = ref(false)
const tab = computed<AsrTab>(() => settingsOpen.value ? 'settings'
  : speechStore.activeTab === 'realtime' ? 'realtime' : 'batch')
const microphone = computed(() => speechStore.devices.find(d => d.id === speechStore.selectedDeviceId)?.name
  || (locale.value === 'en' ? 'System input' : '系统默认输入'))
const languageLabel = computed(() => speechStore.language === 'en' ? asrMsg.value.languageEn
  : speechStore.language === 'zh' ? asrMsg.value.languageZh : asrMsg.value.languageAuto)

const asrCapability = computed(() => runtimeStore.snapshot.capabilities.asr)
const isModelMissing = computed(() => asrCapability.value.status === 'missing')

const realtimeModelOptions = computed(() => {
  if (modelsStore.models.length) {
    return modelsStore.models
      .filter(m => isSelectableInstalledModel(m) && isOfflineAsrModel(m))
      .map(m => m.id)
  }
  return snapshotOfflineModels(runtimeStore.snapshot.models, asrCapability.value.modelId)
})
const automaticModel = computed(() => preferenceStore.preferences.audio.asrModel ||
  (realtimeModelOptions.value.includes(asrCapability.value.modelId || '') ? asrCapability.value.modelId : ''))

const streamingModel = computed(() =>
  preferenceStore.preferences.audio.captionModel || ZIPFORMER_STREAMING_MODEL_ID
)
const streamingModelMissing = computed(() => modelsStore.models.length > 0 &&
  !modelsStore.models.some(m => m.id === streamingModel.value && isStreamingAsrModel(m) && isSelectableInstalledModel(m))
)
const streamingHint = computed(() =>
  asrMsg.value.captionModeStreamingHint.replace('{model}', streamingModel.value)
)
const captionStartTitle = computed(() =>
  speechStore.captionMode === 'streaming' ? streamingHint.value : asrMsg.value.captionModeSegmentedHint
)
function openCaptionModel() {
  void router.push({ path: '/settings', query: { tab: 'audio', focus: 'caption-model' } })
}
const isRealtimeBusy = computed(() =>
  ['starting', 'recording', 'finalizing'].includes(speechStore.realtimeState)
)


const waveformStatusText = computed(() => {
  switch (speechStore.realtimeState) {
    case 'starting':
      return (locale.value === 'en' ? 'Preparing microphone and recognition…' : '准备麦克风…')
    case 'recording':
      return (locale.value === 'en' ? 'Recording · recognizing speech' : '正在录音')
    case 'finalizing':
      return (locale.value === 'en' ? 'Finishing recognition…' : '正在转成文字…')
    case 'completed':
      return (locale.value === 'en' ? 'Recording complete' : '录音已完成')
    case 'canceled':
      return (locale.value === 'en' ? 'Recording discarded' : '已取消本次录音，未提交结果')
    case 'error':
      return (locale.value === 'en' ? 'Recording interrupted' : '录音异常中断')
    default:
      return speechStore.micTesting ? (locale.value === 'en' ? 'Testing microphone · input level' : '正在试音 · 检测输入电平') : (locale.value === 'en' ? 'Ready to record' : '准备录音')
  }
})

const resultStatusLabel = computed(() => {
  if (speechStore.realtimeState === 'recording') return (locale.value === 'en' ? 'Live preview' : '实时预览')
  if (speechStore.realtimeState === 'completed') return (locale.value === 'en' ? 'Final transcript' : '最终结果')
  if (speechStore.realtimeState === 'canceled') return (locale.value === 'en' ? 'Canceled' : '已取消')
  return (locale.value === 'en' ? 'Waiting for recording' : '等待录音')
})

function retryLastAction() {
  speechStore.lastError = null
  if (tab.value === 'realtime' && speechStore.captions && speechStore.realtimeState === 'error') {
    void speechStore.startRealtime(true)
  } else void speechStore.loadDevices()
}

const blockedNavigation = ref(false)
const navigationNotice = ref<HTMLElement | null>(null)

async function canLeaveRealtime() {
  if (isRealtimeBusy.value) {
    blockedNavigation.value = true
    await nextTick()
    navigationNotice.value?.focus()
    return false
  }
  const stopped = await speechStore.finishMicTest()
  if (isRealtimeBusy.value) return canLeaveRealtime()
  blockedNavigation.value = !stopped
  if (!stopped) {
    await nextTick()
    navigationNotice.value?.focus()
  }
  return stopped
}

const switching = ref(false)
async function openTab(next: AsrTab) {
  if (next === tab.value || switching.value) return
  // A pending microphone test can acquire the device after the click. Await it
  // and confirm release before unmounting the panel that owns the Stop button.
  if (tab.value === 'settings') {
    switching.value = true
    const stopped = await speechStore.finishMicTest().finally(() => { switching.value = false })
    if (!stopped) {
      blockedNavigation.value = true
      await nextTick()
      navigationNotice.value?.focus()
      return
    }
  }
  blockedNavigation.value = false
  settingsOpen.value = next === 'settings'
  if (next !== 'settings') speechStore.activeTab = next
}

async function stopAndShowResult() {
  if (speechStore.realtimeState !== 'recording') return
  await openTab('realtime')
  await speechStore.stopRealtime()
}

onBeforeRouteLeave(canLeaveRealtime)

onMounted(() => {
  const requested = router.currentRoute.value.query.tab
  if (requested === 'batch' || requested === 'file') speechStore.activeTab = 'batch'
  else if (requested === 'realtime') speechStore.activeTab = 'realtime'
  else if (requested === 'settings') settingsOpen.value = true
  speechStore.initEventListeners()
  void speechStore.loadDevices()
  if (!modelsStore.models.length) void modelsStore.refreshCatalog()
})

onUnmounted(() => {
  if (!isRealtimeBusy.value) {
    speechStore.disposeEventListeners()
    void speechStore.finishMicTest()
  }
})
</script>

<template>
  <div>
    <PageHeader :title="t('nav.asr')" :subtitle="t('asrPage.subtitle')">
      <template #actions>
        <StatusIndicator v-if="asrCapability.status !== 'available'" :status="asrCapability.status" />
      </template>
    </PageHeader>

    <!-- 模型缺失引导 -->
    <div
      v-if="isModelMissing"
      class="mb-4 flex items-center justify-between gap-3 rounded-[var(--radius-card)] border border-[var(--warn-line)] bg-[var(--warn-light)] px-4 py-3 text-xs text-[var(--warn)]"
    >
      <div class="flex items-center gap-2">
        <AlertCircle class="h-4 w-4 shrink-0" />
        <span>{{ asrMsg.modelMissingHint }}</span>
      </div>
      <button
        type="button"
        class="v-btn v-btn-secondary shrink-0 whitespace-normal py-1 text-xs"
        @click="router.push('/models')"
      >
        {{ asrMsg.modelMissingBtn }}
      </button>
    </div>

    <!-- 错误与重试提示 -->
    <div
      v-if="speechStore.lastError"
      class="mb-4 flex items-center justify-between gap-3 rounded-[var(--radius-card)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-4 py-3 text-xs text-[var(--danger)]"
    >
      <div class="flex items-center gap-2">
        <AlertCircle class="h-4 w-4 shrink-0" />
        <span>
          <strong>[{{ speechStore.lastError.code }}]</strong>
          <template v-if="speechStore.captions && speechStore.lastError.code === 'FORBIDDEN'">
            {{ speechStore.captionMode === 'streaming' ? asrMsg.captionStreamingDenied : asrMsg.captionSegmentedDenied }}
          </template>
          <template v-else>{{ speechStore.lastError.message }}</template>
          <span v-if="speechStore.captions && ['MODEL_NOT_FOUND', 'MODEL_NOT_READY', 'UNSUPPORTED', 'NOT_FOUND'].includes(speechStore.lastError.code)">
            {{ speechStore.captionMode === 'streaming' ? asrMsg.captionStreamingModelHint : asrMsg.captionSegmentedModelHint }}
            <button type="button" class="underline" @click="router.push('/models')">{{ asrMsg.modelMissingBtn }}</button>
          </span>
        </span>
      </div>
      <button
        v-if="speechStore.lastError.retryable"
        type="button"
        class="v-btn v-btn-secondary shrink-0 py-1 text-xs"
        @click="retryLastAction"
      >
        <RotateCcw class="h-3.5 w-3.5" />
        {{ asrMsg.retry }}
      </button>
    </div>

    <SectionTabs prefix="tab" :label="t('nav.asr')" :items="tabs" :active="tab" @choose="openTab" />

    <div v-if="tab === 'realtime' || isRealtimeBusy" data-testid="realtime-strip"
      class="recording-strip sticky top-0 z-10">
      <WaveformView
        :bars="speechStore.level.bars"
        :elapsed-seconds="speechStore.elapsedSeconds"
        :active="speechStore.realtimeState === 'recording' || speechStore.micTesting"
        :status-text="waveformStatusText"
      />
      <div class="flex flex-wrap items-center gap-2">
        <button
          v-if="!isRealtimeBusy"
          type="button" data-testid="start-captions"
          :title="captionStartTitle"
          class="v-btn v-btn-secondary"
          :disabled="speechStore.permission.microphone === 'denied'"
          @click="speechStore.startRealtime(true)"
        >
          <Captions class="h-4 w-4" />
          {{ locale === 'en' ? 'Live captions' : '悬浮字幕' }}
        </button>
        <button
          v-if="!isRealtimeBusy"
          type="button"
          data-testid="btn-start-realtime"
          class="v-btn v-btn-primary"
          :disabled="speechStore.permission.microphone === 'denied'"
          @click="speechStore.startRealtime()"
        >
          <Mic class="h-4 w-4" />
          {{ locale === 'en' ? 'Start recording' : '开始录音' }}
        </button>
        <button
          v-else
          type="button"
          data-testid="btn-stop-realtime"
          class="v-btn v-btn-primary"
          :disabled="speechStore.realtimeState === 'finalizing' || speechStore.realtimeState === 'starting'"
          @click="stopAndShowResult"
        >
          <Loader2 v-if="speechStore.realtimeState === 'finalizing'" class="h-4 w-4 animate-spin" />
          <Square v-else class="h-4 w-4" />
          {{ speechStore.realtimeState === 'finalizing' ? (locale === 'en' ? 'Finishing…' : '处理中…')
            : speechStore.realtimeState === 'starting' ? (locale === 'en' ? 'Preparing…' : '准备中…')
            : (locale === 'en' ? 'Stop recording' : '停止录音') }}
        </button>

        <button
          type="button"
          v-if="isRealtimeBusy"
          data-testid="btn-cancel-realtime"
          class="v-btn v-btn-secondary"
          :disabled="speechStore.realtimeState !== 'recording'"
          @click="speechStore.cancelRealtime()"
        >
          <X class="h-4 w-4" />
          {{ locale === 'en' ? 'Cancel recording' : '取消录音' }}
        </button>
        <button v-if="tab !== 'realtime'" type="button" class="v-btn v-btn-secondary"
          data-testid="return-to-realtime" @click="openTab('realtime')">{{ asrMsg.returnToRecording }}</button>
      </div>
    </div>
    <p v-if="blockedNavigation && (isRealtimeBusy || speechStore.micTesting)" ref="navigationNotice"
      data-testid="asr-navigation-notice" role="alert" tabindex="-1"
      class="rounded border border-[var(--warn-line)] bg-[var(--warn-light)] px-3 py-2 v-text-aux text-[var(--warn)]">
      {{ isRealtimeBusy
        ? (locale === 'en' ? 'Stop recording or wait for it to finish before switching pages.' : '请先停止录音或等它结束，再切换页面。')
        : (locale === 'en' ? 'Microphone test is still active. Stop it under Transcription settings, then try again.' : '麦克风测试未能停止。重试后再离开。') }}
    </p>
    <div id="tab-panel" role="tabpanel" :aria-labelledby="'tab-' + tab" class="mt-3">
      <BatchTranscriptionPanel v-if="tab === 'batch'" />
      <div v-else-if="tab === 'realtime'" class="space-y-3">
        <div v-if="!isRealtimeBusy" class="mb-3 flex min-w-0 flex-wrap items-center justify-between gap-x-5 gap-y-2">
          <button type="button" data-testid="asr-settings-summary"
            class="inline-flex max-w-full cursor-pointer flex-wrap items-center gap-x-2 text-xs text-[var(--muted)] hover:text-[var(--accent)]"
            @click="openTab('settings')">
            <span>{{ microphone }}</span>
            <span>· {{ languageLabel }}</span>
            <span>· {{ modes.find(m => m.value === speechStore.mode)?.label }}</span>
            <span class="text-[var(--accent)]">{{ asrMsg.tabSettings }} ›</span>
          </button>
          <button type="button" data-testid="caption-model-settings" :title="streamingHint"
            class="inline-flex min-w-0 max-w-full cursor-pointer items-center gap-1.5 text-xs text-[var(--accent)] hover:underline"
            @click="openCaptionModel">
            <span class="shrink-0">{{ asrMsg.captionModelLink }}</span>
            <span class="truncate text-[var(--muted)]">{{ streamingModel }}</span>
            <span v-if="streamingModelMissing" class="shrink-0 text-[var(--warn)]">{{ asrMsg.captionModelUnavailable }}</span>
            <span aria-hidden="true">›</span>
          </button>
        </div>
        <p v-if="speechStore.permission.microphone === 'denied'" role="alert" class="text-xs text-[var(--warn)]">
          {{ locale === 'en' ? 'Allow microphone access in System Settings.' : '请在系统设置中允许使用麦克风。' }}
        </p>
        <div class="space-y-2">
          <p v-if="speechStore.actualModel" data-testid="actual-model" class="text-xs text-[var(--muted)]">
            {{ asrMsg.actualModel }}：{{ speechStore.actualModel }}
          </p>
          <TranscriptView
            :has-result="speechStore.hasResult"
            :display-text="speechStore.displayText"
            :raw-text="speechStore.rawText"
            :selected-text="speechStore.selectedText"
            :segments="speechStore.finalSegments"
            :partial-segment="speechStore.partialSegment"
            :view-tab="speechStore.resultViewTab"
            :status-label="resultStatusLabel"
            :empty-title="locale === 'en' ? 'Waiting for speech' : '等待录音'"
            :empty-subtitle="locale === 'en' ? 'Start recording to see your transcript here.' : '开始录音后，转写结果会显示在这里。'"
            :export-notice="speechStore.exportNotice"
            :warnings="speechStore.warnings"
            @update:view-tab="speechStore.resultViewTab = $event"
            @export-txt="speechStore.exportResultTxt()"
          />
        </div>
      </div>
      <section v-else class="recording-preferences">
        <p class="text-xs text-[var(--muted)]">{{ isRealtimeBusy ? asrMsg.captionLockedHint : asrMsg.settingsScope }}</p>
        <div class="asr-settings">
          <DevicePicker
            :devices="speechStore.devices"
            :selected-device-id="speechStore.selectedDeviceId"
            :loading="speechStore.devicesLoading"
            :permission="speechStore.permission"
            :mic-testing="speechStore.micTesting"
            :level="speechStore.level"
            :disabled="isRealtimeBusy || switching"
            @select="speechStore.selectDevice"
            @refresh="speechStore.loadDevices()"
            @toggle-test="speechStore.toggleMicTest()"
          />

          <p v-if="speechStore.captions && isRealtimeBusy" class="text-sm text-[var(--muted)]">
            {{ speechStore.actualModel }} · {{ speechStore.captionMode === 'streaming' ? asrMsg.captionModeStreaming : asrMsg.captionModeSegmented }} · {{ locale === 'en' ? 'Verbatim' : '保留原文' }}
          </p>
          <template v-else>
            <div>
              <label for="realtime-model-select" class="mb-1.5 block text-xs font-medium text-[var(--muted)]">{{ asrMsg.realtimeModel }}</label>
              <select
                id="realtime-model-select"
                v-model="speechStore.selectedModel"
                data-testid="realtime-model"
                :disabled="isRealtimeBusy"
                class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm text-[var(--ink)]"
              >
              <option value="">{{ asrMsg.modelAuto }}{{ automaticModel ? ' · ' + automaticModel : '' }}</option>
                <option v-for="id in realtimeModelOptions" :key="id" :value="id">{{ id }}</option>
                <option
                  v-if="speechStore.selectedModel && !realtimeModelOptions.includes(speechStore.selectedModel)"
                  :value="speechStore.selectedModel"
                >
                  {{ speechStore.selectedModel }}
                </option>
              </select>
              <p v-if="realtimeModelOptions.length === 0" class="mt-1.5 text-xs leading-relaxed text-[var(--warn)]">
                {{ asrMsg.realtimeModelEmpty }}
              </p>
              <p v-else class="mt-1.5 text-xs leading-relaxed text-[var(--muted)]">{{ asrMsg.realtimeModelHint }}</p>
            </div>

            <div>
              <label for="asr-language" class="mb-1.5 block text-xs font-medium text-[var(--muted)]">{{ asrMsg.realtimeLanguage }}</label>
              <select
                id="asr-language"
                v-model="speechStore.language"
                :disabled="isRealtimeBusy"
                class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm text-[var(--ink)]"
              >
                <option value="">{{ asrMsg.languageAuto }}</option>
                <option value="zh">{{ asrMsg.languageZh }}</option>
                <option value="en">{{ asrMsg.languageEn }}</option>
              </select>
            </div>

            <div>
              <label class="mb-1.5 block text-xs font-medium text-[var(--muted)]">{{ asrMsg.mode }}</label>
              <div class="flex flex-wrap gap-2">
                <button
                  v-for="item in modes"
                  :key="item.value"
                  type="button"
                  :data-testid="`mode-${item.value}`"
                  :aria-pressed="speechStore.mode === item.value"
                  :disabled="isRealtimeBusy"
                  class="rounded-[var(--radius-control)] border px-3 py-1.5 text-xs font-medium transition-colors"
                  :class="
                    speechStore.mode === item.value
                      ? 'border-[var(--accent)] bg-[var(--accent-light)] text-[var(--accent)]'
                      : 'border-[var(--line)] bg-[var(--paper)] text-[var(--ink)] hover:bg-[var(--bg)]'
                  "
                  @click="speechStore.mode = item.value"
                >
                  {{ item.label }}
                </button>
              </div>
              <div class="mode-hint text-xs text-[var(--muted)]">
                {{ asrMsg.modeHint }}
              </div>
            </div>
          </template>
        </div>
        <CaptionStylePanel
          :streaming-hint="streamingHint"
          v-model:mode="speechStore.captionMode"
          v-model:caption-style="speechStore.captionStyle"
          v-model:font-size="speechStore.captionFontSize"
          v-model:opacity="speechStore.captionOpacity"
          v-model:lines="speechStore.captionLines"
          :disabled="isRealtimeBusy"
        />
      </section>
    </div>
  </div>
</template>

<style scoped>
.recording-strip {
  display:flex; align-items:center; flex-wrap:wrap; gap:18px; justify-content:space-between;
  background:var(--surface); border:1px solid var(--line); border-radius:16px;
  padding:18px 21px; margin:0 0 22px;
}
[data-testid=btn-stop-realtime] { order:3; color:white; background:#d73349; border-color:transparent; }
[data-testid=btn-stop-realtime] svg { fill:currentColor; }
[data-testid=btn-stop-realtime]:hover:not(:disabled) { background:#bc243e; }
[data-testid=btn-cancel-realtime], [data-testid=start-captions], [data-testid=return-to-realtime]
{ color:var(--muted); padding:6px; border:0; background:transparent; box-shadow:none; }
[data-testid=return-to-realtime] { order:-1; }
.asr-settings > div { border-bottom:1px solid var(--line); padding:15px 0; }
.asr-settings > div:not(:first-child) { display:grid; align-items:center; grid-template-columns:minmax(6rem,1fr) minmax(0,2fr); gap:8px 14px; }
.asr-settings > div:not(:first-child) > :not(label) { grid-column:2; justify-self:end; justify-content:flex-end; text-align:right; }
.asr-settings > div:not(:first-child) > label { font-size:var(--text-body); font-weight:500; color:var(--ink); margin:0; }
.asr-settings select { width:auto; max-width:100%; }
.recording-preferences :deep(:disabled) { opacity:.6; background:var(--surface); }
.recording-preferences > :last-child { margin-top:16px; padding:0; border:0; }
@container (max-width:42rem) { .recording-strip { padding:12px; gap:12px; } }
</style>
