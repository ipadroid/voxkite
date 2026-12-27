import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import { getSpeechBridge } from '@/services/speech'
import { normalizeSpeechMode } from '@/stores/batch'
import { normalizeCaptionPunctuation, usePreferenceStore } from '@/stores/preferences'
import type { CaptionPunctuationPolicy } from '@/types/preferences'
import type { ModelViewItem } from '@/types/models'
import type { ModelResidencyInfo, RuntimeSnapshot, ServiceError } from '@/types/runtime'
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
export const STREAMING_ASR_MODEL_IDS = [
  ZIPFORMER_STREAMING_MODEL_ID,
  'x-asr-160ms-streaming-zipformer-zh-en-punct-int8',
  'x-asr-480ms-streaming-zipformer-zh-en-punct-int8'
] as const

// 判断模型是否为真流式（true_streaming）实时字幕模型。
export function isStreamingAsrModel(model: { id?: string; capabilities?: string[] } | string): boolean {
  if (typeof model === 'string') {
    return (STREAMING_ASR_MODEL_IDS as readonly string[]).includes(model)
  }
  if ((model.capabilities ?? []).includes('true_streaming')) return true
  return Boolean(model.id && (STREAMING_ASR_MODEL_IDS as readonly string[]).includes(model.id))
}

function normalizeCap(cap: string): string {
  return cap.trim().toLowerCase()
}

function hasCapability(caps: string[] | undefined, target: 'offline' | 'true_streaming'): boolean {
  if (!caps?.length) return false
  return caps.some((c) => {
    const n = normalizeCap(c)
    if (target === 'true_streaming') return n === 'true_streaming' || n === 'streaming:true_streaming'
    return n === 'offline' || n === 'streaming:offline'
  })
}

// 判断模型是否仅支持流式（用于排除普通识别、分段字幕和文件转写中的仅流式模型）。
export function isStreamingOnlyAsrModel(
  model: { id?: string; capabilities?: string[] } | string,
  snapshotModels?: ModelResidencyInfo[]
): boolean {
  if (typeof model === 'string') {
    const id = model.trim()
    if (!id) return false
    if ((STREAMING_ASR_MODEL_IDS as readonly string[]).includes(id)) return true
    const matched = snapshotModels?.find((m) => m.id === id && (!m.task || m.task === 'asr'))
    if (matched) return isStreamingOnlyAsrModel(matched)
    return false
  }
  if (model.id && (STREAMING_ASR_MODEL_IDS as readonly string[]).includes(model.id)) return true
  if (!model.capabilities?.length) return false
  return hasCapability(model.capabilities, 'true_streaming') && !hasCapability(model.capabilities, 'offline')
}

function isBlockedAsrModelId(id: string, catalogModels: ModelViewItem[], snapshotModels?: ModelResidencyInfo[]): boolean {
  const fromCatalog = catalogModels.find((m) => m.id === id && (!m.task || m.task === 'asr'))
  if (fromCatalog?.verification === 'blocked') return true
  const fromSnap = snapshotModels?.find((m) => m.id === id && (!m.task || m.task === 'asr'))
  return fromSnap?.verification === 'blocked' || fromSnap?.state?.toLowerCase() === 'blocked'
}

// 提取离线兼容 ASR 模型列表：保持已装目录优先；目录未加载时由运行时快照兜底，统一排除仅流式与 blocked。
export function listOfflineAsrModelOptions(params: {
  catalogModels: ModelViewItem[]
  snapshot: RuntimeSnapshot
}): string[] {
  const { catalogModels, snapshot } = params
  if (catalogModels.length > 0) {
    return catalogModels
      .filter((m) => {
        if (!m.installedOnDisk || m.verification === 'blocked' || m.task !== 'asr') return false
        if (isStreamingOnlyAsrModel(m)) return false
        if (m.capabilities?.length && !hasCapability(m.capabilities, 'offline')) return false
        return true
      })
      .map((m) => m.id)
      .filter(Boolean)
  }

  const ids = new Set<string>()
  const snapshotModels = snapshot.models ?? []
  const capabilityModel = snapshot.capabilities.asr.modelId?.trim()
  if (
    capabilityModel &&
    !isStreamingOnlyAsrModel(capabilityModel, snapshotModels) &&
    !isBlockedAsrModelId(capabilityModel, catalogModels, snapshotModels)
  ) {
    const capInfo = snapshotModels.find((m) => m.id === capabilityModel && (!m.task || m.task === 'asr'))
    if (!capInfo?.capabilities?.length || hasCapability(capInfo.capabilities, 'offline')) {
      ids.add(capabilityModel)
    }
  }
  for (const m of snapshotModels) {
    if (m.task !== 'asr' || !m.id || m.verification === 'blocked' || m.state?.toLowerCase() === 'blocked') continue
    if (isStreamingOnlyAsrModel(m)) continue
    if (m.capabilities?.length && !hasCapability(m.capabilities, 'offline')) continue
    ids.add(m.id)
  }
  return [...ids]
}

// 解析「自动选择」选项的展示模型名，绝不误显示流式模型 ID。
export function resolveAutoOfflineAsrLabelModel(params: {
  preferredModel?: string
  catalogModels: ModelViewItem[]
  snapshot: RuntimeSnapshot
}): string {
  const { preferredModel, catalogModels, snapshot } = params
  const snapshotModels = snapshot.models ?? []
  const pref = preferredModel?.trim()
  if (
    pref &&
    !isStreamingOnlyAsrModel(pref, snapshotModels) &&
    !isBlockedAsrModelId(pref, catalogModels, snapshotModels)
  ) {
    return pref
  }
  const capId = snapshot.capabilities.asr.modelId?.trim()
  if (
    capId &&
    !isStreamingOnlyAsrModel(capId, snapshotModels) &&
    !isBlockedAsrModelId(capId, catalogModels, snapshotModels)
  ) {
    const capInfo = snapshotModels.find((m) => m.id === capId && (!m.task || m.task === 'asr'))
    if (!capInfo?.capabilities?.length || hasCapability(capInfo.capabilities, 'offline')) {
      return capId
    }
  }
  return listOfflineAsrModelOptions({ catalogModels, snapshot })[0] ?? ''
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
  const selectedDeviceId = ref<string>('')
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

  // 识别设置（继承全局 defaultMode，缺省 fast；实时会话期间锁定不被异步偏好覆盖）
  const preferenceStore = usePreferenceStore()
  const preferredDefaultMode = computed<SpeechMode>(() =>
    normalizeSpeechMode(preferenceStore.preferences.textProcessing?.defaultMode)
  )
  const language = ref('')
  const mode = ref<SpeechMode>(preferredDefaultMode.value)
  const selectedModel = ref('')
  // 本次会话实际使用的模型（优先 startRealtime 返回的 model，未回显时回退请求时锁定的选择）
  const actualModel = ref('')
  const activeRequestedMode = ref<SpeechMode>(mode.value)
  const activeFileRequestedMode = ref<SpeechMode>(mode.value)
  const activeCaptionPunctuation = ref<CaptionPunctuationPolicy>('auto')
  let pendingDefaultMode: SpeechMode | null = null

  watch(preferredDefaultMode, (next, prev) => {
    if (next === prev) return
    if (['starting', 'recording', 'finalizing'].includes(realtimeState.value)) {
      pendingDefaultMode = next
      return
    }
    pendingDefaultMode = null
    mode.value = next
  })

  watch(realtimeState, (state) => {
    if (pendingDefaultMode !== null && !['starting', 'recording', 'finalizing'].includes(state)) {
      mode.value = pendingDefaultMode
      pendingDefaultMode = null
    }
  })

  // 普通实时模型自动跟随「设置」默认模型 preferences.audio.asrModel；开始后锁定，本次会话不被偏好变化改写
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
  const selectedSegmentTexts = new Map<number, string>()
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
    selectedSegmentTexts.clear()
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
        const p = partialSegment.value
        if (
          p &&
          p.segmentId === ev.segmentId &&
          (ev.revision === 0 || ev.revision >= p.revision)
        ) {
          partialSegment.value = null
        }

        const idx = finalSegments.value.findIndex((s) => s.segmentId === ev.segmentId)
        if (idx >= 0) {
          const existing = finalSegments.value[idx]
          if (ev.revision > 0 && existing.revision > ev.revision) {
            return
          }
        }

        const isCaption = captions.value
        const rawSegText = isCaption ? (ev.rawText ?? ev.text) : ev.text
        const displaySegText = isCaption ? (ev.selectedText ?? ev.text) : ev.text
        if (isCaption) {
          selectedSegmentTexts.set(ev.segmentId, displaySegText)
        }
        const seg: ASRSegment = {
          segmentId: ev.segmentId,
          revision: ev.revision,
          startSample: ev.startSample ?? 0,
          endSample: ev.endSample ?? 0,
          startMs: ev.startSample || ev.endSample ? Math.floor(((ev.startSample ?? 0) * 1000) / 16000) : undefined,
          endMs: ev.startSample || ev.endSample ? Math.floor(((ev.endSample ?? 0) * 1000) / 16000) : undefined,
          text: rawSegText
        }
        if (idx >= 0) {
          finalSegments.value[idx] = seg
        } else {
          finalSegments.value.push(seg)
        }
        finalSegments.value.sort((a, b) => {
          if (a.startSample !== b.startSample) return a.startSample - b.startSample
          return a.segmentId - b.segmentId
        })
        rawText.value = finalSegments.value.map((s) => s.text).join(' ').trim()
        selectedText.value = isCaption
          ? finalSegments.value
              .map((s) => selectedSegmentTexts.get(s.segmentId) ?? s.text)
              .join(' ')
              .trim()
          : rawText.value
        if (ev.warnings?.length) {
          warnings.value = ev.warnings
        }
      }),
      bridge.onASRCompleted((ev) => {
        if (ev.sessionId) {
          if (!acceptsRealtimeEvent(ev)) return
          applyCompletedEvent(ev)
          realtimeState.value = 'completed'
          stopTimer()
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
    const fallbackMode = ev.sessionId ? activeRequestedMode.value : activeFileRequestedMode.value
    actualMode.value = ev.mode || fallbackMode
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

  function handleTaskFailed(ev: TaskProgressEvent) {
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
      if (!selectedDeviceId.value && list.length > 0) {
        const def = list.find((d) => d.isDefault)
        selectedDeviceId.value = def?.id ?? ''
      }
    } catch (err) {
      lastError.value = normalizeError(err)
    } finally {
      devicesLoading.value = false
    }
  }

  async function selectDevice(id: string) {
    lastError.value = null
    try {
      await getSpeechBridge().selectInputDevice(id)
      selectedDeviceId.value = id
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
          micTesting.value = false
          level.value = { ...level.value, rms: 0, peak: 0, db: -60, bars: [...DEFAULT_BARS] }
        } else {
          await bridge.startMicTest()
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
    realtimeState.value = 'starting'
    activeSessionId.value = ''
    captions.value = floating
    lastError.value = null
    if (!await finishMicTest()) {
      realtimeState.value = 'error'
      return
    }
    // 开始即锁定本次模型、文字处理模式与字幕参数；悬浮字幕强制保留原文（raw）
    const prefAudio = usePreferenceStore().preferences.audio
    const isStreamingCaptions = floating && captionMode.value === 'streaming'
    const streamingCaptionModel = prefAudio.captionModel || ZIPFORMER_STREAMING_MODEL_ID
    const requestedModel = isStreamingCaptions ? streamingCaptionModel : selectedModel.value
    const requestedMode: SpeechMode = floating ? 'raw' : mode.value
    const lockedCaptionPunctuation = normalizeCaptionPunctuation(prefAudio.captionPunctuation)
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
              mode: requestedMode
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
      activeRequestedMode.value = requestedMode
      activeCaptionPunctuation.value = lockedCaptionPunctuation
      actualMode.value = requestedMode
      activeSessionId.value = id
      activeGeneration.value += 1
      realtimeState.value = 'recording'
      startTimer()
    } catch (err) {
      realtimeState.value = 'error'
      lastError.value = normalizeError(err)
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
    const requestedMode = mode.value
    activeFileRequestedMode.value = requestedMode
    actualMode.value = requestedMode
    fileState.value = 'running'
    fileProgress.value = 0
    fileStage.value = 'uploading'
    try {
      const refTask = await getSpeechBridge().transcribeFile({
        filePath: selectedFilePath.value,
        model: selectedModel.value,
        language: language.value,
        mode: requestedMode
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
    activeRequestedMode,
    activeCaptionPunctuation,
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
