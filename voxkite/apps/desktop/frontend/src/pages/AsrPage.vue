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
import StatusIndicator from '@/components/StatusIndicator.vue'
import TranscriptView from '@/components/TranscriptView.vue'
import WaveformView from '@/components/WaveformView.vue'
import { useModelsStore } from '@/stores/models'
import { useRuntimeStore } from '@/stores/runtime'
import { useSpeechStore } from '@/stores/speech'
import type { SpeechMode } from '@/types/speech'

const { t, locale } = useI18n()
const asrMsg = computed(() => (locale.value === 'en' ? asrMessages.en : asrMessages['zh-CN']))
const router = useRouter()
const preferenceStore = usePreferenceStore()
const runtimeStore = useRuntimeStore()
const modelsStore = useModelsStore()
const speechStore = useSpeechStore()

const modes: Array<{ value: SpeechMode; label: string }> = [
  { value: 'raw', label: '原始识别' },
  { value: 'fast', label: '快速纠错' },
  { value: 'smart', label: '智能纠错' },
  { value: 'rewrite', label: '智能润色' }
]

const asrCapability = computed(() => runtimeStore.snapshot.capabilities.asr)
const isModelMissing = computed(() => asrCapability.value.status === 'missing')

// 普通实时只列真实已安装的离线 ASR 模型：优先模型目录（installedOnDisk + offline 能力）；
// 目录尚未加载时用运行时快照兜底（与文件面板同源），并排除流式 Zipformer（非离线）。
const realtimeModelOptions = computed<string[]>(() => {
  const fromCatalog = modelsStore.models
    .filter((m) => m.installedOnDisk && m.verification !== 'blocked' && m.task === 'asr' && (m.capabilities ?? []).includes('offline'))
    .map((m) => m.id)
    .filter(Boolean)
  if (modelsStore.models.length > 0) return fromCatalog

  const ids = new Set<string>()
  const capabilityModel = runtimeStore.snapshot.capabilities.asr.modelId
  if (capabilityModel && capabilityModel !== 'zipformer-streaming-zh-en') ids.add(capabilityModel)
  for (const m of runtimeStore.snapshot.models ?? []) {
    if (m.task !== 'asr' || !m.id || m.id === 'zipformer-streaming-zh-en') continue
    if (m.capabilities?.length && !m.capabilities.includes('offline')) continue
    ids.add(m.id)
  }
  return [...ids]
})

const captionStartTitle = computed(() =>
  speechStore.captionMode === 'streaming'
    ? asrMsg.value.captionModeStreamingHint
    : asrMsg.value.captionModeSegmentedHint
)
const isRealtimeBusy = computed(() =>
  ['starting', 'recording', 'finalizing'].includes(speechStore.realtimeState)
)
const isFileTab = computed(() => speechStore.activeTab !== 'realtime')

const waveformStatusText = computed(() => {
  switch (speechStore.realtimeState) {
    case 'starting':
      return (locale.value === 'en' ? 'Preparing microphone and recognition…' : '正在初始化麦克风与识别会话...')
    case 'recording':
      return (locale.value === 'en' ? 'Recording · recognizing speech' : '正在录音 · 实时识别中')
    case 'finalizing':
      return (locale.value === 'en' ? 'Finishing recognition…' : '正在排空尾段音频并生成最终结果...')
    case 'completed':
      return (locale.value === 'en' ? 'Recording complete' : '录音已完成')
    case 'canceled':
      return (locale.value === 'en' ? 'Recording discarded' : '已取消本次录音，未提交结果')
    case 'error':
      return (locale.value === 'en' ? 'Recording interrupted' : '录音异常中断')
    default:
      return speechStore.micTesting ? (locale.value === 'en' ? 'Testing microphone · input level' : '正在试音 · 检测输入电平') : (locale.value === 'en' ? 'Ready to record' : '点击「开始录音」即可开始实时识别')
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
  if (speechStore.activeTab === 'realtime') {
    if (speechStore.captions && speechStore.realtimeState === 'error') void speechStore.startRealtime(true)
    else void speechStore.loadDevices()
  }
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

async function openBatch() {
  if (await canLeaveRealtime()) speechStore.activeTab = 'batch'
}

onBeforeRouteLeave(canLeaveRealtime)

onMounted(() => {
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
        <StatusIndicator :status="asrCapability.status" />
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

    <!-- 双 Tab 切换栏（实时录音 / 文件与批量转写） -->
    <div class="mb-3 flex flex-wrap gap-x-5 border-b border-[var(--line)]">
      <button
        type="button"
        data-testid="tab-realtime"
        class="-mb-px border-b-2 pb-2.5 text-sm font-medium transition-colors cursor-pointer"
        :class="
          !isFileTab
            ? 'border-[var(--accent)] text-[var(--accent)] font-semibold'
            : 'border-transparent text-[var(--muted)] hover:text-[var(--ink)]'
        "
        @click="speechStore.activeTab = 'realtime'"
      >
        {{ asrMsg.tabRealtime }}
      </button>
      <button
        type="button"
        data-testid="tab-batch"
        class="-mb-px border-b-2 pb-2.5 text-sm font-medium transition-colors cursor-pointer"
        :class="
          isFileTab
            ? 'border-[var(--accent)] text-[var(--accent)] font-semibold'
            : 'border-transparent text-[var(--muted)] hover:text-[var(--ink)]'
        "
        @click="openBatch"
      >
        {{ asrMsg.tabBatch }}
      </button>
    </div>

    <!-- 文件转写使用面板内独立设置（自动 + Fast 默认），不继承下方实时设置 -->
    <BatchTranscriptionPanel v-if="isFileTab" />

    <!-- 实时录音控制与结果共用一列 -->
    <div v-else class="space-y-3">
      <div class="v-card flex flex-wrap items-center justify-between gap-2 px-3 py-2" data-testid="realtime-strip">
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
              @click="speechStore.stopRealtime()"
            >
              <Loader2 v-if="speechStore.realtimeState === 'finalizing'" class="h-4 w-4 animate-spin" />
              <Square v-else class="h-4 w-4" />
              {{ speechStore.realtimeState === 'finalizing' ? (locale === 'en' ? 'Finishing…' : '处理中...') : (locale === 'en' ? 'Stop recording' : '停止录音') }}
            </button>

            <button
              type="button"
              data-testid="btn-cancel-realtime"
              class="v-btn v-btn-secondary"
              :disabled="speechStore.realtimeState !== 'recording'"
              @click="speechStore.cancelRealtime()"
            >
              <X class="h-4 w-4" />
              {{ locale === 'en' ? 'Cancel' : '取消' }}
            </button>
        </div>
        <WaveformView
            :bars="speechStore.level.bars"
            :elapsed-seconds="speechStore.elapsedSeconds"
            :active="speechStore.realtimeState === 'recording' || speechStore.micTesting"
            :status-text="waveformStatusText"
          />

      </div>
      <p v-if="blockedNavigation && (isRealtimeBusy || speechStore.micTesting)" ref="navigationNotice"
        data-testid="asr-navigation-notice" role="alert" tabindex="-1"
        class="rounded border border-[var(--warn-line)] bg-[var(--warn-light)] px-3 py-2 v-text-aux text-[var(--warn)]">
        {{ isRealtimeBusy
          ? (locale === 'en' ? 'Stop recording or wait for it to finish before switching pages.' : '请先停止录音或等它结束，再切换页面。')
          : (locale === 'en' ? 'Microphone test is still active. Stop it under Transcription settings, then try again.' : '试音仍在运行。请在「转写设置」停止试音后重试。') }}
      </p>
      <!-- 结果占据工作区主体 -->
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
          :empty-title="locale === 'en' ? 'Waiting for speech' : '等待实时语音识别'"
          :empty-subtitle="locale === 'en' ? 'Start recording to see your transcript here.' : '点击开始录音后即可看到识别结果。'"
          :export-notice="speechStore.exportNotice"
          :warnings="speechStore.warnings"
          @update:view-tab="speechStore.resultViewTab = $event"
          @export-txt="speechStore.exportResultTxt()"
        />
      </div>
        <!-- 识别设置卡片 -->
        <details class="v-card space-y-3 px-4 py-3">
          <summary class="cursor-pointer v-text-body font-semibold text-[var(--ink)]">{{ locale === 'en' ? 'Transcription settings' : '转写设置' }}</summary>

          <DevicePicker
            :devices="speechStore.devices"
            :selected-device-id="speechStore.selectedDeviceId"
            :loading="speechStore.devicesLoading"
            :permission="speechStore.permission"
            :mic-testing="speechStore.micTesting"
            :level="speechStore.level"
            :disabled="isRealtimeBusy"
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
              <option value="">{{ asrMsg.modelAuto }}{{ preferenceStore.preferences.audio.asrModel || asrCapability.modelId ? ' · ' + (preferenceStore.preferences.audio.asrModel || asrCapability.modelId) : '' }}</option>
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
            <label class="mb-1.5 block text-xs font-medium text-[var(--muted)]">识别语言</label>
            <select
              v-model="speechStore.language"
              :disabled="isRealtimeBusy"
              class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm text-[var(--ink)]"
            >
              <option value="">自动识别</option>
              <option value="zh">中文（普通话）</option>
              <option value="en">英文（English）</option>
            </select>
          </div>

          <div>
            <label class="mb-1.5 block text-xs font-medium text-[var(--muted)]">文本处理模式</label>
            <div class="flex flex-wrap gap-2">
              <button
                v-for="item in modes"
                :key="item.value"
                type="button"
                :data-testid="`mode-${item.value}`"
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
            <div class="mt-2.5 rounded-[var(--radius-control)] border border-[var(--accent-line)] bg-[var(--accent-light)] px-3 py-2 text-xs text-[var(--muted)]">
              默认快速纠错（不调用 LLM）；智能模式仅在最终识别后调用本地 LLM。
            </div>
          </div>
          </template>
          <CaptionStylePanel
            v-model:mode="speechStore.captionMode"
            v-model:caption-style="speechStore.captionStyle"
            v-model:font-size="speechStore.captionFontSize"
            v-model:opacity="speechStore.captionOpacity"
            v-model:lines="speechStore.captionLines"
            :disabled="isRealtimeBusy"
          />


        </details>
    </div>
  </div>
</template>
