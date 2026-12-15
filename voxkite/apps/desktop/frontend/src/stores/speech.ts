import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import { getSpeechBridge } from '@/services/speech'
import { usePreferenceStore } from '@/stores/preferences'
import type { ModelViewItem } from '@/types/models'
import type { ServiceError } from '@/types/runtime'
import type {
  ASRSegment,
  ASRTextEvent,
  AudioDevice,
  AudioLevelEvent,
  FileTaskState,
  PermissionStatus,
  RealtimeStartRequest,
  RealtimeState,
  SpeechMode,
  SpeechTab,
  TaskProgressEvent
} from '@/types/speech'

const DEFAULT_BARS = Array.from({ length: 24 }, () => 0)

// 悬浮字幕显示选项
export type CaptionMode = 'streaming' | 'segmented'
export type CaptionStyle = 'capsule' | 'ink' | 'frost' | 'blue'

export const ZIPFORMER_STREAMING_MODEL_ID = 'zipformer-streaming-zh-en'

type AsrMetadata = { id?: string; task?: string; capabilities?: string[]; verification?: string }

export function isStreamingAsrModel(model: AsrMetadata): boolean {
  if (model.task === 'asr_online') return true
  return model.task === 'asr' && (
    !!model.capabilities?.includes('true_streaming') ||
    (!model.capabilities?.length && model.id === ZIPFORMER_STREAMING_MODEL_ID)
  )
}

export function isOfflineAsrModel(model: AsrMetadata): boolean {
  return model.task === 'asr' && model.verification !== 'blocked' && !isStreamingAsrModel(model)
    && (!model.capabilities?.length || model.capabilities.includes('offline'))
}

// Older services may only supply a capability ID. A known online or blocked
// model is never an ordinary ASR candidate, even when listed as the default.
export function snapshotOfflineModels(models: AsrMetadata[] = [], defaultId = ''): string[] {
  const ids = new Set<string>()
  if (defaultId && isOfflineAsrModel(models.find(m => m.id === defaultId) ?? { id: defaultId, task: 'asr' })) {
    ids.add(defaultId)
  }
  for (const model of models) {
    if (model.id && isOfflineAsrModel(model)) ids.add(model.id)
  }
  return [...ids]
}

export function isSelectableInstalledModel(item: ModelViewItem): boolean {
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

export const CAPTION_STYLES: CaptionStyle[] = ['capsule', 'ink', 'frost', 'blue']
export const CAPTION_STYLE_STORAGE_KEY = 'voxkite.caption-style.v1'
export const MIN_CAPTION_FONT_SIZE = 16
export const MAX_CAPTION_FONT_SIZE = 36
export const DEFAULT_CAPTION_FONT_SIZE = 22
export const MIN_CAPTION_OPACITY = 40
export const MAX_CAPTION_OPACITY = 100
export const DEFAULT_CAPTION_OPACITY = 95
export const MIN_CAPTION_LINES = 1
export const MAX_CAPTION_LINES = 3
export const DEFAULT_CAPTION_LINES = 2

export interface CaptionStyleParams {
  captionStyle: CaptionStyle
  captionFontSize: number
  captionOpacity: number
  captionLines: number
}

function clampCaptionNumber(value: unknown, min: number, max: number, fallback: number): number {
  if (typeof value !== 'number' || !Number.isFinite(value)) return fallback
  return Math.min(max, Math.max(min, Math.round(value)))
}

export function clampCaptionFontSize(value: unknown): number {
  return clampCaptionNumber(value, MIN_CAPTION_FONT_SIZE, MAX_CAPTION_FONT_SIZE, DEFAULT_CAPTION_FONT_SIZE)
}

export function clampCaptionOpacity(value: unknown): number {
  return clampCaptionNumber(value, MIN_CAPTION_OPACITY, MAX_CAPTION_OPACITY, DEFAULT_CAPTION_OPACITY)
}

export function clampCaptionLines(value: unknown): number {
  return clampCaptionNumber(value, MIN_CAPTION_LINES, MAX_CAPTION_LINES, DEFAULT_CAPTION_LINES)
}

export function normalizeCaptionStyle(value: unknown): CaptionStyle {
  return CAPTION_STYLES.includes(value as CaptionStyle) ? (value as CaptionStyle) : 'capsule'
}

export function loadCaptionStyleParams(): CaptionStyleParams {
  const defaults: CaptionStyleParams = {
    captionStyle: 'capsule',
    captionFontSize: DEFAULT_CAPTION_FONT_SIZE,
    captionOpacity: DEFAULT_CAPTION_OPACITY,
    captionLines: DEFAULT_CAPTION_LINES
  }
  try {
    if (typeof localStorage === 'undefined') return defaults
    const raw = localStorage.getItem(CAPTION_STYLE_STORAGE_KEY)
    if (!raw) return defaults
    const parsed = JSON.parse(raw) as Partial<Record<keyof CaptionStyleParams, unknown>>
    return {
      captionStyle: normalizeCaptionStyle(parsed.captionStyle),
      captionFontSize: clampCaptionFontSize(parsed.captionFontSize),
      captionOpacity: clampCaptionOpacity(parsed.captionOpacity),
      captionLines: clampCaptionLines(parsed.captionLines)
    }
  } catch {
    return defaults
  }
}

export const useSpeechStore = defineStore('speech', () => {
  const activeTab = ref<SpeechTab>('realtime')
  const devices = ref<AudioDevice[]>([])
  const devicesLoading = ref(false)
  const permission = ref<PermissionStatus>({ microphone: 'unknown' })

  const micTesting = ref(false)
  const level = ref<AudioLevelEvent>({
    sessionId: '',
    rms: 0,
    peak: 0,
    db: -60,
    bars: [...DEFAULT_BARS],
    overflowCount: 0,
    droppedBytes: 0
  })

  // 实时识别状态
  const captions = ref(false)
  const realtimeState = ref<RealtimeState>('idle')
  const activeSessionId = ref('')
  const activeGeneration = ref(0)
  const elapsedSeconds = ref(0)
  let elapsedTimer: ReturnType<typeof setInterval> | null = null

  // 识别设置（默认 fast，绝不默认调用 LLM）
  const language = ref('')
  const mode = ref<SpeechMode>('fast')
  const selectedModel = ref('')
  // 本次会话实际使用的模型（优先 startRealtime 返回的 model，未回显时回退请求时锁定的选择）
  const actualModel = ref('')

  // 普通实时模型自动跟随「设置」默认模型 preferences.audio.asrModel；开始后锁定，本次会话不被偏好变化改写
  const preferenceStore = usePreferenceStore()
  const selectedDeviceId = computed(
    () => preferenceStore.activeInputId ?? preferenceStore.preferences.audio.inputDeviceId ?? ''
  )
  let micTestId = ''
  // The Go pumps can finish before the start RPC returns its generated ID.
  // Buffer only terminal events, only for that handshake, and bound the map.
  const earlyTerminal = new Map<string, () => void>()
  function deferTerminal(id: string, apply: () => void) {
    if (!id || realtimeState.value !== 'starting') return false
    if (!earlyTerminal.has(id)) {
      if (earlyTerminal.size >= 16) earlyTerminal.delete(earlyTerminal.keys().next().value!)
      earlyTerminal.set(id, apply)
    }
    return true
  }
  const preferredAsrModel = computed(
    () =>
      preferenceStore.preferences.audio.asrModel ?? ''
  )
  watch(
    preferredAsrModel,
    (value) => {
      if (!['starting', 'recording', 'finalizing'].includes(realtimeState.value)) {
        selectedModel.value = value
      }
    },
    { immediate: true }
  )

  // 悬浮字幕：模式独立切换（不落本地存储），样式参数落本地存储（仅样式四项）
  const captionMode = ref<CaptionMode>('streaming')
  const initialCaptionStyle = loadCaptionStyleParams()
  const captionStyle = ref<CaptionStyle>(initialCaptionStyle.captionStyle)
  const captionFontSize = ref(initialCaptionStyle.captionFontSize)
  const captionOpacity = ref(initialCaptionStyle.captionOpacity)
  const captionLines = ref(initialCaptionStyle.captionLines)

  watch(captionStyle, (value) => {
    const normalized = normalizeCaptionStyle(value)
    if (normalized !== value) captionStyle.value = normalized
  })
  watch(captionFontSize, (value) => {
    const clamped = clampCaptionFontSize(value)
    if (clamped !== value) captionFontSize.value = clamped
  })
  watch(captionOpacity, (value) => {
    const clamped = clampCaptionOpacity(value)
    if (clamped !== value) captionOpacity.value = clamped
  })
  watch(captionLines, (value) => {
    const clamped = clampCaptionLines(value)
    if (clamped !== value) captionLines.value = clamped
  })
  watch([captionStyle, captionFontSize, captionOpacity, captionLines], () => {
    try {
      if (typeof localStorage === 'undefined') return
      const params: CaptionStyleParams = {
        captionStyle: normalizeCaptionStyle(captionStyle.value),
        captionFontSize: clampCaptionFontSize(captionFontSize.value),
        captionOpacity: clampCaptionOpacity(captionOpacity.value),
        captionLines: clampCaptionLines(captionLines.value)
      }
      localStorage.setItem(CAPTION_STYLE_STORAGE_KEY, JSON.stringify(params))
    } catch {
      // 本地存储不可用（隐私模式等）时静默跳过，仅本会话生效
    }
  })

  // 转写结果（实时与文件共用展示区，保留原文与整理结果）
  const finalSegments = ref<ASRSegment[]>([])
  const partialSegment = ref<ASRSegment | null>(null)
  const rawText = ref('')
  const selectedText = ref('')
  const normalizedText = ref('')
  const rewrittenText = ref('')
  const actualMode = ref<string>('fast')
  const warnings = ref<string[]>([])
  const resultViewTab = ref<'selected' | 'raw'>('selected')

  // 文件转写状态
  const selectedFilePath = ref('')
  const selectedFileName = ref('')
  const fileTaskId = ref('')
  const fileState = ref<FileTaskState>('idle')
  const fileProgress = ref(0)
  const fileStage = ref('')

  const lastError = ref<ServiceError | null>(null)
  const exportNotice = ref('')
  const unsubscribers: Array<() => void> = []

  const hasResult = computed(() => {
    return (
      selectedText.value.trim().length > 0 ||
      rawText.value.trim().length > 0 ||
      finalSegments.value.length > 0 ||
      (partialSegment.value?.text.trim().length ?? 0) > 0
    )
  })

  const displayText = computed(() => {
    if (resultViewTab.value === 'raw') {
      return rawText.value || finalSegments.value.map((s) => s.text).join('\n')
    }
    return selectedText.value || rawText.value || finalSegments.value.map((s) => s.text).join('\n')
  })

  function startTimer() {
    stopTimer()
    elapsedSeconds.value = 0
    elapsedTimer = setInterval(() => {
      elapsedSeconds.value += 1
    }, 1000)
  }

  function stopTimer() {
    if (elapsedTimer !== null) {
      clearInterval(elapsedTimer)
      elapsedTimer = null
    }
  }

  function resetTranscript() {
    finalSegments.value = []
    partialSegment.value = null
    actualModel.value = ''
    rawText.value = ''
    selectedText.value = ''
    normalizedText.value = ''
    rewrittenText.value = ''
    warnings.value = []
    exportNotice.value = ''
  }

  function initEventListeners() {
    if (unsubscribers.length) return
    const bridge = getSpeechBridge()
    unsubscribers.push(
      bridge.onAudioLevel((ev) => {
        const expected = micTesting.value ? micTestId
          : ['recording', 'finalizing'].includes(realtimeState.value) ? activeSessionId.value : ''
        if (!expected || ev.sessionId !== expected) return
        level.value = {
          ...ev,
          bars: ev.bars?.length ? ev.bars : [...DEFAULT_BARS]
        }
      }),
      bridge.onASRPartial((ev) => {
        if (!acceptsRealtimeEvent(ev)) return
        partialSegment.value = {
          segmentId: ev.segmentId,
          revision: ev.revision,
          startSample: ev.startSample ?? 0,
          endSample: ev.endSample ?? 0,
          text: ev.text
        }
      }),
      bridge.onASRFinal((ev) => {
        if (!acceptsRealtimeEvent(ev)) return
        partialSegment.value = null
        const idx = finalSegments.value.findIndex((s) => s.segmentId === ev.segmentId)
        const seg: ASRSegment = {
          segmentId: ev.segmentId,
          revision: ev.revision,
          startSample: ev.startSample ?? 0,
          endSample: ev.endSample ?? 0,
          startMs: ev.startSample || ev.endSample ? Math.floor(((ev.startSample ?? 0) * 1000) / 16000) : undefined,
          endMs: ev.startSample || ev.endSample ? Math.floor(((ev.endSample ?? 0) * 1000) / 16000) : undefined,
          text: ev.text
        }
        if (idx >= 0) {
          finalSegments.value[idx] = seg
        } else {
          finalSegments.value.push(seg)
        }
        rawText.value = finalSegments.value.map((s) => s.text).join(' ').trim()
        selectedText.value = rawText.value
      }),
      bridge.onASRCompleted((ev) => {
        if (ev.sessionId) {
          if (!deferTerminal(ev.sessionId, () => completeRealtime(ev))) completeRealtime(ev)
          return
        }
        if (ev.taskId && ev.taskId === fileTaskId.value) {
          applyCompletedEvent(ev)
        }
      }),
      bridge.onTaskUpdated((ev) => {
        handleTaskUpdated(ev)
      }),
      bridge.onTaskFailed((ev) => {
        handleTaskFailed(ev)
      })
    )
  }

  function disposeEventListeners() {
    while (unsubscribers.length > 0) {
      const off = unsubscribers.pop()
      off?.()
    }
    stopTimer()
  }

  function acceptsRealtimeEvent(ev: ASRTextEvent): boolean {
    if (!activeSessionId.value || ev.sessionId !== activeSessionId.value) {
      return false
    }
    if (!['recording', 'finalizing'].includes(realtimeState.value)) {
      return false
    }
    if (ev.generation > 0 && activeGeneration.value > 0 && ev.generation < activeGeneration.value) {
      return false
    }
    if (ev.generation > activeGeneration.value) {
      activeGeneration.value = ev.generation
    }
    return true
  }

  function applyCompletedEvent(ev: ASRTextEvent) {
    partialSegment.value = null
    if (ev.segments && ev.segments.length > 0) {
      finalSegments.value = ev.segments
    }
    rawText.value = ev.rawText ?? ev.text ?? ''
    normalizedText.value = ev.normalizedText ?? ''
    rewrittenText.value = ev.rewrittenText ?? ''
    selectedText.value = ev.selectedText ?? ev.text ?? rawText.value
    actualMode.value = ev.mode || mode.value
    const eventModel = (ev as ASRTextEvent & { model?: string }).model?.trim()
    if (eventModel) actualModel.value = eventModel
    warnings.value = ev.warnings ?? []
  }

  function handleTaskUpdated(ev: TaskProgressEvent) {
    if (ev.kind === 'asr.file' && ev.taskId === fileTaskId.value) {
      fileStage.value = ev.stage
      fileProgress.value = ev.progress
      if (ev.stage === 'completed') {
        fileState.value = 'completed'
      } else if (ev.stage === 'canceled') {
        fileState.value = 'canceled'
      } else {
        fileState.value = 'running'
      }
      if (ev.error) {
        lastError.value = ev.error
      }
    }
  }

  function completeRealtime(ev: ASRTextEvent) {
    if (!acceptsRealtimeEvent(ev)) return
    applyCompletedEvent(ev)
    realtimeState.value = 'completed'
    stopTimer()
  }

  function handleTaskFailed(ev: TaskProgressEvent) {
    if (!ev.taskId) return
    if (ev.kind === 'asr.realtime') {
      if (deferTerminal(ev.taskId, () => handleTaskFailed(ev))) return
      if (ev.taskId !== activeSessionId.value || !['recording', 'finalizing'].includes(realtimeState.value)) return
    } else if (ev.kind !== 'asr.file' || ev.taskId !== fileTaskId.value || !['running', 'validating'].includes(fileState.value)) {
      return
    }
    lastError.value = ev.error ?? {
      code: 'INTERNAL',
      message: ev.message || '语音识别任务失败',
      retryable: true
    }
    if (ev.kind === 'asr.file' && ev.taskId === fileTaskId.value) {
      fileState.value = 'error'
      fileStage.value = 'failed'
    } else if (ev.kind === 'asr.realtime' && ev.taskId === activeSessionId.value) {
      realtimeState.value = 'error'
      partialSegment.value = null
      level.value = { ...level.value, rms: 0, peak: 0, db: -60, bars: [...DEFAULT_BARS] }
      stopTimer()
    }
  }

  async function loadDevices() {
    devicesLoading.value = true
    try {
      const bridge = getSpeechBridge()
      const [list, perm] = await Promise.all([bridge.listInputDevices(), bridge.getPermissionStatus()])
      devices.value = list
      permission.value = perm
    } catch (err) {
      lastError.value = normalizeError(err)
    } finally {
      devicesLoading.value = false
    }
  }

  async function selectDevice(id: string) {
    lastError.value = null
    try {
      await preferenceStore.selectInputDevice(id)
    } catch (err) {
      lastError.value = normalizeError(err)
    }
  }

  let micTestTransition: Promise<boolean> | null = null

  function toggleMicTest() {
    if (micTestTransition) return micTestTransition
    const bridge = getSpeechBridge()
    lastError.value = null
    const transition = (async () => {
      try {
        if (micTesting.value) {
          await bridge.stopMicTest()
          micTestId = ''
          micTesting.value = false
          level.value = { ...level.value, rms: 0, peak: 0, db: -60, bars: [...DEFAULT_BARS] }
        } else {
          const test = await bridge.startMicTest()
          micTestId = test?.sessionId || test?.taskId || ''
          micTesting.value = true
        }
        return true
      } catch (err) {
        lastError.value = normalizeError(err)
        return false
      }
    })()
    micTestTransition = transition
    void transition.finally(() => { micTestTransition = null })
    return transition
  }

  async function finishMicTest() {
    if (micTestTransition) await micTestTransition
    return micTesting.value ? toggleMicTest() : true
  }

  async function startRealtime(floating = false) {
    if (['starting', 'recording', 'finalizing'].includes(realtimeState.value)) return
    earlyTerminal.clear()
    realtimeState.value = 'starting'
    activeSessionId.value = ''
    captions.value = floating
    lastError.value = null
    if (!await finishMicTest()) {
      realtimeState.value = 'error'
      return
    }
    // 开始即锁定本次模型与字幕参数；实时字幕优先使用偏好中的流式字幕模型，空则回落默认 Zipformer；分段字幕用普通所选模型（空=自动）
    const isStreamingCaptions = floating && captionMode.value === 'streaming'
    const streamingCaptionModel = usePreferenceStore().preferences.audio.captionModel || ZIPFORMER_STREAMING_MODEL_ID
    const requestedModel = isStreamingCaptions ? streamingCaptionModel : selectedModel.value
    const captionFields = {
      captionMode: captionMode.value,
      captionStyle: normalizeCaptionStyle(captionStyle.value),
      captionFontSize: clampCaptionFontSize(captionFontSize.value),
      captionOpacity: clampCaptionOpacity(captionOpacity.value),
      captionLines: clampCaptionLines(captionLines.value)
    }
    try {
      const request: RealtimeStartRequest = isStreamingCaptions
        ? {
            deviceId: selectedDeviceId.value,
            captions: true,
            model: streamingCaptionModel,
            language: '',
            mode: 'raw' as const,
            ...captionFields
          }
        : floating
          ? {
              deviceId: selectedDeviceId.value,
              captions: true,
              model: selectedModel.value,
              language: language.value,
              mode: 'raw',
              ...captionFields
            }
          : {
              deviceId: selectedDeviceId.value,
              model: selectedModel.value,
              language: language.value,
              mode: mode.value
            }
      const refTask = await getSpeechBridge().startRealtime(request)
      const id = refTask.sessionId || refTask.taskId
      if (realtimeState.value !== 'starting') {
        await getSpeechBridge().cancelRealtime(id)
        return
      }
      resetTranscript()
      const returnedModel = refTask.model?.trim()
      actualModel.value = returnedModel || requestedModel
      activeSessionId.value = id
      activeGeneration.value = 0
      realtimeState.value = 'recording'
      startTimer()
      earlyTerminal.get(id)?.()
    } catch (err) {
      realtimeState.value = 'error'
      lastError.value = normalizeError(err)
    } finally {
      earlyTerminal.clear()
    }
  }

  async function stopRealtime() {
    if (!activeSessionId.value || realtimeState.value !== 'recording') return
    const sid = activeSessionId.value
    realtimeState.value = 'finalizing'
    stopTimer()
    try {
      const ev = await getSpeechBridge().stopRealtime(sid)
      if (activeSessionId.value !== sid) return
      applyCompletedEvent(ev)
      realtimeState.value = 'completed'
    } catch (err) {
      if (activeSessionId.value !== sid || String(realtimeState.value) === 'completed') return
      realtimeState.value = 'error'
      lastError.value = normalizeError(err)
    } finally {
      level.value = { ...level.value, rms: 0, peak: 0, db: -60, bars: [...DEFAULT_BARS] }
    }
  }

  async function cancelRealtime() {
    if (realtimeState.value !== 'recording') return
    const sid = activeSessionId.value
    realtimeState.value = 'canceled'
    stopTimer()
    partialSegment.value = null
    try {
      if (sid) {
        await getSpeechBridge().cancelRealtime(sid)
      }
    } catch (err) {
      lastError.value = normalizeError(err)
    } finally {
      if (activeSessionId.value === sid) activeSessionId.value = ''
      level.value = { ...level.value, rms: 0, peak: 0, db: -60, bars: [...DEFAULT_BARS] }
    }
  }

  async function pickAudioFile() {
    lastError.value = null
    try {
      const path = await getSpeechBridge().pickAudioFile()
      if (path) {
        setSelectedFile(path)
      }
    } catch (err) {
      lastError.value = normalizeError(err)
    }
  }

  function setSelectedFile(path: string) {
    selectedFilePath.value = path
    const parts = path.split(/[/\\]/)
    selectedFileName.value = parts[parts.length - 1] || path
    lastError.value = null
    fileState.value = 'idle'
    fileProgress.value = 0
  }

  async function startFileTranscription() {
    if (!selectedFilePath.value) {
      lastError.value = { code: 'INVALID_ARGUMENT', message: '请先选择 .wav 音频文件', retryable: false }
      return
    }
    lastError.value = null
    resetTranscript()
    fileState.value = 'running'
    fileProgress.value = 0
    fileStage.value = 'uploading'
    try {
      const refTask = await getSpeechBridge().transcribeFile({
        filePath: selectedFilePath.value,
        model: selectedModel.value,
        language: language.value,
        mode: mode.value
      })
      fileTaskId.value = refTask.taskId
    } catch (err) {
      fileState.value = 'error'
      lastError.value = normalizeError(err)
    }
  }

  async function cancelFileTranscription() {
    if (!fileTaskId.value) return
    try {
      await getSpeechBridge().cancelFileTask(fileTaskId.value)
      fileState.value = 'canceled'
      fileStage.value = 'canceled'
    } catch (err) {
      lastError.value = normalizeError(err)
    }
  }

  async function exportResultTxt() {
    const content = displayText.value
    if (!content.trim()) return
    lastError.value = null
    try {
      const bridge = getSpeechBridge()
      const targetPath = await bridge.pickExportTxtPath('voxkite-transcript.txt')
      if (!targetPath) return
      await bridge.exportText(targetPath, content)
      exportNotice.value = `已导出至 ${targetPath}`
    } catch (err) {
      lastError.value = normalizeError(err)
    }
  }

  return {
    activeTab,
    devices,
    selectedDeviceId,
    devicesLoading,
    permission,
    micTesting,
    level,
    realtimeState,
    captions,
    activeSessionId,
    activeGeneration,
    elapsedSeconds,
    language,
    mode,
    selectedModel,
    actualModel,
    captionMode,
    captionStyle,
    captionFontSize,
    captionOpacity,
    captionLines,
    finalSegments,
    partialSegment,
    rawText,
    selectedText,
    normalizedText,
    rewrittenText,
    actualMode,
    warnings,
    resultViewTab,
    selectedFilePath,
    selectedFileName,
    fileTaskId,
    fileState,
    fileProgress,
    fileStage,
    lastError,
    exportNotice,
    hasResult,
    displayText,
    initEventListeners,
    disposeEventListeners,
    loadDevices,
    selectDevice,
    toggleMicTest,
    finishMicTest,
    startRealtime,
    stopRealtime,
    cancelRealtime,
    pickAudioFile,
    setSelectedFile,
    startFileTranscription,
    cancelFileTranscription,
    exportResultTxt,
    resetTranscript
  }
})

function normalizeError(err: unknown): ServiceError {
  if (err && typeof err === 'object' && 'code' in err && 'message' in err) {
    return err as ServiceError
  }
  const message = err instanceof Error ? err.message : String(err)
  return {
    code: message.match(/\b(FORBIDDEN|MODEL_NOT_READY|MODEL_NOT_FOUND|UNSUPPORTED|NOT_FOUND)\b/)?.[1] ?? 'INTERNAL',
    message,
    retryable: true
  }
}
