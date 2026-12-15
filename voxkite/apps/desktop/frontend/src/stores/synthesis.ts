import { usePreferenceStore } from '@/stores/preferences'
import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref, watch } from 'vue'
import { getSynthesisBridge } from '@/services/synthesis'
import type {
  AudioDevice,
  ExportWAVResult,
  PlayState,
  ServiceError,
  SynthState,
  TTSModelInfo,
  TTSProgressEvent,
  TTSVoiceInfo
} from '@/types/synthesis'

export const MAX_TTS_TEXT_BYTES = 20 * 1024
export const RECENT_VOICE_IDS_STORAGE_KEY = 'voxkite.tts.recentVoiceIds.v1'
const MAX_RECENT_VOICES = 8
const VOICE_ID_PATTERN = /^[A-Za-z0-9_-]{1,64}$/

export interface BodyGenerationSnapshot {
  taskId: string
  text: string
  modelId: string
  voiceId: string
  speed: number
}

interface GenerationParams {
  text: string
  modelId: string
  voiceId: string
  speed: number
}

function loadRecentVoiceIds(): string[] {
  try {
    if (typeof localStorage === 'undefined') return []
    const raw = localStorage.getItem(RECENT_VOICE_IDS_STORAGE_KEY)
    if (!raw) return []
    const parsed = JSON.parse(raw) as unknown
    if (!Array.isArray(parsed)) return []
    const ids: string[] = []
    for (const item of parsed) {
      if (typeof item === 'string' && VOICE_ID_PATTERN.test(item) && !ids.includes(item)) {
        ids.push(item)
      }
      if (ids.length >= MAX_RECENT_VOICES) break
    }
    return ids
  } catch {
    return []
  }
}

function voiceNumericSuffix(voice: TTSVoiceInfo): string {
  const match = voice.id.match(/(\d+)$/)
  if (!match) return ''
  return String(Number(match[1])).padStart(2, '0')
}

function voiceSearchText(voice: TTSVoiceInfo): string {
  const suffix = voiceNumericSuffix(voice)
  const rawSuffix = voice.id.match(/(\d+)$/)?.[1] ?? ''
  const genderZh = voice.gender === 'female' ? '女声' : voice.gender === 'male' ? '男声' : ''
  const genderEn = voice.gender === 'female' ? 'female' : voice.gender === 'male' ? 'male' : ''
  const languageZh =
    voice.language === 'zh'
      ? '中文'
      : voice.language === 'en-us'
        ? '美式英语 英语'
        : voice.language === 'en-gb'
          ? '英式英语 英语'
          : voice.language
  const languageEn =
    voice.language === 'zh'
      ? 'Chinese'
      : voice.language === 'en-us'
        ? 'English US American'
        : voice.language === 'en-gb'
          ? 'English UK British'
          : voice.language
  return [
    voice.id,
    voice.name,
    voice.language,
    voice.gender,
    rawSuffix,
    suffix,
    `${languageZh}${genderZh} ${suffix}`,
    `${languageZh}${genderZh}${suffix}`,
    `${languageEn} ${genderEn} ${suffix}`,
    `${languageEn} ${genderEn}${suffix}`
  ]
    .join(' ')
    .toLowerCase()
}

export const useSynthesisStore = defineStore('synthesis', () => {
  const text = ref('')
  const loadingVoices = ref(false)
  const installed = ref(false)
  const missingReason = ref('')
  const models = ref<TTSModelInfo[]>([])
  const voices = ref<TTSVoiceInfo[]>([])
  const selectedModelId = ref('')
  const prefs = usePreferenceStore()
  let lastDefault: string | undefined
  const selectedLanguage = ref('')
  const selectedVoiceId = ref('')
  const voiceFilter = ref('')
  const speed = ref(1.0)

  const outputDevices = ref<AudioDevice[]>([])
  const selectedDeviceId = computed(() => prefs.activeOutputId ?? prefs.preferences.audio.outputDeviceId ?? '')

  const currentTaskId = ref<string | null>(null)
  const previewTaskId = ref<string | null>(null)
  const previewVoiceId = ref('')
  const previewSynthState = ref<SynthState>('idle')
  const previewPlayState = ref<PlayState>('idle')
  const previewError = ref<ServiceError | null>(null)
  const completedSnapshot = ref<BodyGenerationSnapshot | null>(null)
  const recentVoiceIds = ref<string[]>(loadRecentVoiceIds())

  const synthState = ref<SynthState>('idle')
  const playState = ref<PlayState>('idle')
  const chunkIndex = ref(0)
  const totalChunks = ref(0)
  const playedBytes = ref(0)
  const totalBytes = ref(0)
  const sampleRate = ref(0)
  const durationMs = ref(0)

  const exporting = ref(false)
  const exportResult = ref<ExportWAVResult | null>(null)
  const error = ref<ServiceError | null>(null)

  let unsubscribeProgress: (() => void) | null = null
  let bodyLaunching = false
  let previewLaunching = false
  let bodyLaunchSeq = 0
  let previewLaunchSeq = 0
  let pendingBodyParams: GenerationParams | null = null
  // 任务引用返回前，进度可能已到达。只保留少量任务的最新快照，确认 ID 后再应用。
  const earlyProgress = new Map<string, TTSProgressEvent>()
  let retiredBodyId = ''
  onScopeDispose(disposeSubscription)

  watch(selectedModelId, (id) => {
    const options = voices.value.filter(v => v.modelId === id)
    if (!options.some(v => v.id === selectedVoiceId.value)) {
      selectedVoiceId.value = (options.find(v => v.language === 'zh') ?? options[0])?.id || ''
    }
    if (!options.some(v => v.language === selectedLanguage.value)) selectedLanguage.value = ''
  }, { flush: 'sync' })

  const textByteLength = computed(() => new TextEncoder().encode(text.value).length)

  const selectedModel = computed(
    () => models.value.find((m) => m.id === selectedModelId.value) ?? models.value[0] ?? null
  )

  const minSpeed = computed(() => selectedModel.value?.minSpeed ?? 0.5)
  const maxSpeed = computed(() => selectedModel.value?.maxSpeed ?? 2.0)

  const availableLanguages = computed(() => {
    const langs = new Set<string>()
    for (const v of voices.value) {
      if (!selectedModelId.value || v.modelId === selectedModelId.value) {
        if (v.language) langs.add(v.language)
      }
    }
    return Array.from(langs)
  })

  const filteredVoices = computed(() => {
    const q = voiceFilter.value.trim().toLowerCase()
    const matched = voices.value
      .map((voice, index) => ({ voice, index }))
      .filter(({ voice }) => {
        if (selectedModelId.value && voice.modelId !== selectedModelId.value) return false
        if (selectedLanguage.value && voice.language !== selectedLanguage.value) return false
        if (!q) return true
        return voiceSearchText(voice).includes(q)
      })

    const recentRank = (voiceId: string) => {
      const index = recentVoiceIds.value.indexOf(voiceId)
      return index >= 0 ? index + 1 : Number.MAX_SAFE_INTEGER
    }

    return matched
      .sort((a, b) => {
        const aCurrent = a.voice.id === selectedVoiceId.value ? 0 : 1
        const bCurrent = b.voice.id === selectedVoiceId.value ? 0 : 1
        if (aCurrent !== bCurrent) return aCurrent - bCurrent
        const aRank = recentRank(a.voice.id)
        const bRank = recentRank(b.voice.id)
        if (aRank !== bRank) return aRank - bRank
        return a.index - b.index
      })
      .map(({ voice }) => voice)
  })

  const selectedVoice = computed(
    () => voices.value.find((v) => v.id === selectedVoiceId.value) ?? null
  )

  const isSynthesizing = computed(() => synthState.value === 'synthesizing')
  const isPlaying = computed(() => playState.value === 'playing')
  const isPreviewing = computed(
    () =>
      previewSynthState.value === 'synthesizing' ||
      previewPlayState.value === 'playing'
  )
  const isBusy = computed(() => isSynthesizing.value || isPlaying.value)

  const hasCompletedAudio = computed(
    () => Boolean(completedSnapshot.value) && synthState.value === 'completed'
  )

  const isStaleCompletion = computed(() => {
    if (!hasCompletedAudio.value || !completedSnapshot.value) return false
    const snapshot = completedSnapshot.value
    return (
      snapshot.text !== text.value ||
      snapshot.modelId !== selectedModelId.value ||
      snapshot.voiceId !== selectedVoiceId.value ||
      snapshot.speed !== speed.value
    )
  })

  const canSynthesize = computed(
    () =>
      installed.value &&
      Boolean(selectedModelId.value) &&
      Boolean(selectedVoiceId.value) &&
      text.value.trim().length > 0 &&
      textByteLength.value <= MAX_TTS_TEXT_BYTES &&
      !exporting.value &&
      !isSynthesizing.value &&
      !isPlaying.value &&
      !isPreviewing.value
  )

  const canExport = computed(
    () =>
      hasCompletedAudio.value &&
      !isStaleCompletion.value &&
      !isSynthesizing.value &&
      !isPlaying.value &&
      !exporting.value &&
      text.value.trim().length > 0 &&
      textByteLength.value <= MAX_TTS_TEXT_BYTES
  )

  const progressPercent = computed(() => {
    if (totalChunks.value <= 0 || synthState.value === 'error') return 0
    if (synthState.value === 'completed' && playState.value === 'idle') return 100
    if (totalBytes.value > 0 && playedBytes.value > 0) {
      return Math.min(100, Math.round((playedBytes.value / totalBytes.value) * 100))
    }
    return Math.min(100, Math.round((Math.max(0, chunkIndex.value - 1) / totalChunks.value) * 100))
  })

  function persistRecentVoiceIds() {
    try {
      if (typeof localStorage === 'undefined') return
      localStorage.setItem(RECENT_VOICE_IDS_STORAGE_KEY, JSON.stringify(recentVoiceIds.value))
    } catch {
      // 最近音色仅是会话便利信息，存储不可用时保留内存列表。
    }
  }

  function rememberVoice(voiceId: string) {
    if (!VOICE_ID_PATTERN.test(voiceId)) return
    recentVoiceIds.value = [
      voiceId,
      ...recentVoiceIds.value.filter((id) => id !== voiceId)
    ].slice(0, MAX_RECENT_VOICES)
    persistRecentVoiceIds()
  }

  function chooseVoice(voiceId: string) {
    selectedVoiceId.value = voiceId
    rememberVoice(voiceId)
  }

  function ensureSubscribed() {
    if (unsubscribeProgress) return
    unsubscribeProgress = getSynthesisBridge().onProgress(handleProgressEvent)
  }

  function disposeSubscription() {
    if (unsubscribeProgress) {
      unsubscribeProgress()
      unsubscribeProgress = null
    }
  }

  function isTerminalEvent(ev: TTSProgressEvent): boolean {
    return (
      ev.synthState === 'canceled' ||
      ev.synthState === 'error' ||
      ev.playState === 'error' ||
      (ev.synthState === 'completed' && ev.playState === 'idle') ||
      (ev.synthState === 'completed' && ev.playState === 'stopped')
    )
  }

  function applyBodyProgress(ev: TTSProgressEvent) {
    synthState.value = ev.synthState
    playState.value = ev.playState
    chunkIndex.value = ev.chunkIndex
    totalChunks.value = ev.totalChunks
    playedBytes.value = ev.playedBytes
    totalBytes.value = ev.totalBytes
    sampleRate.value = ev.sampleRate
    durationMs.value = ev.durationMs
    if (ev.error) {
      error.value = ev.error
    }
    if (ev.synthState === 'completed' && pendingBodyParams) {
      completedSnapshot.value = {
        taskId: ev.taskId,
        text: pendingBodyParams.text,
        modelId: pendingBodyParams.modelId,
        voiceId: pendingBodyParams.voiceId,
        speed: pendingBodyParams.speed
      }
    }
    if (isTerminalEvent(ev)) {
      retiredBodyId = ev.taskId
    }
  }

  function applyPreviewProgress(ev: TTSProgressEvent) {
    previewSynthState.value = ev.synthState
    previewPlayState.value = ev.playState
    if (ev.error) {
      previewError.value = ev.error
    }
    if (isTerminalEvent(ev)) {
      previewTaskId.value = null
    }
  }

  function handleProgressEvent(ev: TTSProgressEvent) {
    if (!ev?.taskId || ev.taskId === retiredBodyId) {
      return
    }

    if (previewTaskId.value && ev.taskId === previewTaskId.value) {
      applyPreviewProgress(ev)
      return
    }
    if (currentTaskId.value && ev.taskId === currentTaskId.value) {
      applyBodyProgress(ev)
      return
    }

    if (bodyLaunching || previewLaunching) {
      const previous = earlyProgress.get(ev.taskId)
      if (previous && isTerminalEvent(previous)) return
      if (!previous && earlyProgress.size >= 16) {
        earlyProgress.delete(earlyProgress.keys().next().value!)
      }
      earlyProgress.set(ev.taskId, ev)
    }
  }

  async function refreshVoices(modelId = '') {
    ensureSubscribed()
    loadingVoices.value = true
    try {
      const res = await getSynthesisBridge().listVoices(modelId)
      installed.value = res.installed
      models.value = res.models ?? []
      voices.value = res.voices ?? []
      missingReason.value = res.reason ?? ''

      const knownVoiceIds = new Set(voices.value.map((v) => v.id))
      const prunedRecent = recentVoiceIds.value.filter((id) => knownVoiceIds.has(id))
      if (prunedRecent.length !== recentVoiceIds.value.length) {
        recentVoiceIds.value = prunedRecent
        persistRecentVoiceIds()
      }

      const preferredModel = prefs.preferences.audio.ttsModel || ''
      if (!isBusy.value && !isPreviewing.value && lastDefault !== preferredModel) {
        lastDefault = preferredModel
        selectedModelId.value = preferredModel || models.value[0]?.id || ''
      }
      if (models.value.length > 0 && !models.value.some((m) => m.id === selectedModelId.value)) {
        selectedModelId.value = preferredModel ? '' : models.value[0].id
      }
      if (!selectedModelId.value) {
        selectedVoiceId.value = ''
      } else if (voices.value.length > 0 && !voices.value.some((v) => v.id === selectedVoiceId.value)) {
        const preferred = voices.value.find((v) => v.language === 'zh') ?? voices.value[0]
        selectedVoiceId.value = preferred.id
      } else if (voices.value.length === 0) {
        selectedVoiceId.value = ''
      }
    } catch (err) {
      installed.value = false
      models.value = []
      voices.value = []
      error.value = normalizeSynthesisError(err)
    } finally {
      loadingVoices.value = false
    }
  }

  async function refreshOutputDevices() {
    try {
      outputDevices.value = (await getSynthesisBridge().listOutputDevices()) ?? []
    } catch {
      outputDevices.value = []
    }
  }

  async function selectOutputDevice(id: string) {
    try {
      await prefs.selectOutputDevice(id)
    } catch (err) {
      error.value = normalizeSynthesisError(err)
    }
  }

  async function launchBody(params: GenerationParams) {
    const launchSeq = ++bodyLaunchSeq
    bodyLaunching = true
    earlyProgress.clear()
    pendingBodyParams = params
    currentTaskId.value = null
    error.value = null
    exportResult.value = null
    synthState.value = 'synthesizing'
    playState.value = 'idle'
    chunkIndex.value = 0
    totalChunks.value = 0
    playedBytes.value = 0
    totalBytes.value = 0
    sampleRate.value = 0
    durationMs.value = 0
    rememberVoice(params.voiceId)

    try {
      const refTask = await getSynthesisBridge().synthesizeAndPlay({
        text: params.text,
        model: params.modelId || undefined,
        voice: params.voiceId,
        speed: params.speed,
        deviceId: selectedDeviceId.value || undefined
      })
      if (launchSeq !== bodyLaunchSeq) {
        try {
          await getSynthesisBridge().cancelSynthesis(refTask.taskId)
        } catch {
          // 启动通道已被取消/取代，晚到任务的取消失败不污染当前任务状态。
        }
        return
      }
      currentTaskId.value = refTask.taskId
      const early = earlyProgress.get(refTask.taskId)
      if (early) handleProgressEvent(early)
    } catch (err) {
      if (launchSeq === bodyLaunchSeq) {
        synthState.value = 'error'
        playState.value = 'idle'
        error.value = normalizeSynthesisError(err)
      }
    } finally {
      if (bodyLaunchSeq === launchSeq) {
        earlyProgress.clear()
        bodyLaunching = false
      }
    }
  }

  async function synthesizeAndPlay() {
    if (bodyLaunching || previewLaunching || !canSynthesize.value) return
    await launchBody({
      text: text.value,
      modelId: selectedModelId.value,
      voiceId: selectedVoiceId.value,
      speed: speed.value
    })
  }

  async function previewVoice(voice: TTSVoiceInfo, sampleText: string) {
    if (
      previewLaunching ||
      bodyLaunching ||
      isPreviewing.value ||
      isSynthesizing.value ||
      isPlaying.value ||
      exporting.value ||
      !voice.id ||
      !sampleText.trim()
    ) {
      return
    }

    const launchSeq = ++previewLaunchSeq
    previewLaunching = true
    earlyProgress.clear()
    previewTaskId.value = null
    previewVoiceId.value = voice.id
    previewError.value = null
    previewSynthState.value = 'synthesizing'
    previewPlayState.value = 'idle'
    rememberVoice(voice.id)

    try {
      const refTask = await getSynthesisBridge().synthesizeAndPlay({
        text: sampleText,
        model: selectedModelId.value || undefined,
        voice: voice.id,
        speed: speed.value,
        deviceId: selectedDeviceId.value || undefined
      })
      if (launchSeq !== previewLaunchSeq) {
        try {
          await getSynthesisBridge().cancelSynthesis(refTask.taskId)
        } catch {
          // 试听启动通道已被停止/取代，忽略晚到任务的取消失败。
        }
        return
      }
      previewTaskId.value = refTask.taskId
      const early = earlyProgress.get(refTask.taskId)
      if (early) handleProgressEvent(early)
    } catch (err) {
      if (launchSeq === previewLaunchSeq) {
        previewSynthState.value = 'error'
        previewPlayState.value = 'error'
        previewError.value = normalizeSynthesisError(err)
      }
    } finally {
      if (previewLaunchSeq === launchSeq) {
        earlyProgress.clear()
        previewLaunching = false
      }
    }
  }

  async function cancelSynthesis() {
    if (!bodyLaunching && !isSynthesizing.value) return
    await stopBody(true)
  }

  async function stopPlayback() {
    if (!bodyLaunching && !isSynthesizing.value && !isPlaying.value) return
    await stopBody(false)
  }

  async function stopBody(cancel: boolean) {
    const seq = ++bodyLaunchSeq
    const id = currentTaskId.value
    bodyLaunching = false
    try {
      if (id) {
        if (cancel) await getSynthesisBridge().cancelSynthesis(id)
        else await getSynthesisBridge().stopPlayback(id)
      }
      if (seq !== bodyLaunchSeq || (id && retiredBodyId === id)) return
      retiredBodyId = id ?? ''
      if (synthState.value === 'synthesizing') synthState.value = 'canceled'
      playState.value = 'stopped'
    } catch (err) {
      // 请求失败时仍需接收后台进度，不能提前丢弃该任务。
      if (seq === bodyLaunchSeq) error.value = normalizeSynthesisError(err)
    }
  }

  async function stopPreview() {
    if (!previewLaunching && !isPreviewing.value) return
    const seq = ++previewLaunchSeq
    const id = previewTaskId.value
    previewLaunching = false
    try {
      if (id) await getSynthesisBridge().stopPlayback(id)
      if (seq !== previewLaunchSeq || previewTaskId.value !== id) return
      previewSynthState.value = 'canceled'
      previewPlayState.value = 'stopped'
      previewTaskId.value = null
    } catch (err) {
      if (seq === previewLaunchSeq) previewError.value = normalizeSynthesisError(err)
    }
  }

  async function exportWAV() {
    if (!canExport.value || !completedSnapshot.value) return
    const snapshot = completedSnapshot.value
    error.value = null
    exportResult.value = null
    exporting.value = true

    let outPath = ''
    try {
      outPath = await getSynthesisBridge().pickExportWavPath('voxkite-speech.wav')
    } catch (err) {
      error.value = normalizeSynthesisError(err)
      exporting.value = false
      return
    }
    if (!outPath || isStaleCompletion.value || completedSnapshot.value !== snapshot) {
      exporting.value = false
      return
    }

    try {
      const res = await getSynthesisBridge().exportWAV(
        {
          text: snapshot.text,
          model: snapshot.modelId || undefined,
          voice: snapshot.voiceId,
          speed: snapshot.speed
        },
        outPath
      )
      exportResult.value = res
    } catch (err) {
      error.value = normalizeSynthesisError(err)
    } finally {
      exporting.value = false
    }
  }

  function clearError() {
    error.value = null
  }

  return {
    text,
    loadingVoices,
    installed,
    missingReason,
    models,
    voices,
    selectedModelId,
    selectedLanguage,
    selectedVoiceId,
    voiceFilter,
    speed,
    minSpeed,
    maxSpeed,
    outputDevices,
    selectedDeviceId,
    currentTaskId,
    previewTaskId,
    previewVoiceId,
    previewSynthState,
    previewPlayState,
    previewError,
    completedSnapshot,
    recentVoiceIds,
    synthState,
    playState,
    chunkIndex,
    totalChunks,
    playedBytes,
    totalBytes,
    sampleRate,
    durationMs,
    exporting,
    exportResult,
    error,
    textByteLength,
    selectedModel,
    availableLanguages,
    filteredVoices,
    selectedVoice,
    isSynthesizing,
    isPlaying,
    isPreviewing,
    isBusy,
    hasCompletedAudio,
    isStaleCompletion,
    canSynthesize,
    canExport,
    progressPercent,
    ensureSubscribed,
    disposeSubscription,
    handleProgressEvent,
    refreshVoices,
    refreshOutputDevices,
    selectOutputDevice,
    chooseVoice,
    synthesizeAndPlay,
    previewVoice,
    cancelSynthesis,
    stopPlayback,
    stopPreview,
    exportWAV,
    clearError
  }
})

function normalizeSynthesisError(err: unknown): ServiceError {
  if (err && typeof err === 'object' && 'code' in err && 'message' in err) {
    return err as ServiceError
  }
  return {
    code: 'INTERNAL',
    message: err instanceof Error ? err.message : String(err),
    retryable: true
  }
}
