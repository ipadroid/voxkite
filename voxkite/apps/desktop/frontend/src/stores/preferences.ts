import { defineStore } from 'pinia'
import { ref } from 'vue'
import { getPreferenceBridge } from '@/services/preferences'
import { getSpeechBridge } from '@/services/speech'
import { getSynthesisBridge } from '@/services/synthesis'
import type { AudioDevice } from '@/types/speech'
import type {
  CaptionPunctuationPolicy,
  HistoryConfig,
  HistoryItem,
  PermissionKind,
  PermissionSummary,
  Preferences,
  RewriteProtectionPolicy,
  TextProcessingMode,
  VocabularyTerm
} from '@/types/preferences'

export function normalizeTextProcessingMode(mode?: string): TextProcessingMode {
  if (mode === 'raw' || mode === 'fast' || mode === 'smart' || mode === 'rewrite') {
    return mode
  }
  return 'fast'
}

export function normalizeRewriteProtection(policy?: string): RewriteProtectionPolicy {
  if (policy === 'balanced' || policy === 'off') {
    return policy
  }
  return 'strict'
}

function normalizeOptionalRewriteProtection(policy?: string): RewriteProtectionPolicy | undefined {
  if (!policy?.trim()) {
    return undefined
  }
  return normalizeRewriteProtection(policy)
}

export function normalizeCaptionPunctuation(policy?: string): CaptionPunctuationPolicy {
  if (policy === 'raw' || policy === 'auto' || policy === 'accurate') {
    return policy
  }
  return 'auto'
}

export const DEFAULT_FONT_SIZE = 17
export const MIN_FONT_SIZE = 15
export const MAX_FONT_SIZE = 22
export const FONT_SIZE_PRESETS = [16, 17, 18, 20] as const

export function clampFontSize(size?: number): number {
  if (typeof size !== 'number' || !Number.isFinite(size)) {
    return DEFAULT_FONT_SIZE
  }
  if (size < MIN_FONT_SIZE || size > MAX_FONT_SIZE) {
    return DEFAULT_FONT_SIZE
  }
  return Math.round(size)
}

export function applyFontSize(size?: number): number {
  const clamped = clampFontSize(size)
  if (typeof document !== 'undefined' && document.documentElement) {
    document.documentElement.style.fontSize = `${clamped}px`
    document.documentElement.style.setProperty('--base-font-size', `${clamped}px`)
  }
  return clamped
}

export function createDefaultPreferences(): Preferences {
  return {
    version: 1,
    general: {
      language: 'zh-CN',
      theme: 'light',
      fontSize: DEFAULT_FONT_SIZE,
      servicePort: 0,
      hideToTrayOnClose: true,
      keepDaemonOnExit: true,
      autoLoadModels: [],
      keepModelsResident: false
    },
    audio: {
      captionPunctuation: 'auto',
      inputDeviceId: '',
      outputDeviceId: '',
      autoGain: false
    },
    performance: {
      profile: 'balanced',
      restrictModelStartup: false,
      idleUnloadEnabled: true,
      idleUnloadSeconds: 300
    },
    textProcessing: {
      defaultMode: 'fast'
    },
    dictation: {
      pttHotkey: 'RightOption',
      toggleHotkey: 'Option+Space',
      pttEnabled: true,
      toggleEnabled: true,
      showHud: true
    },
    privacy: {
      saveAudio: false,
      telemetryEnabled: false,
      cloudSyncEnabled: false
    },
    updatedAt: ''
  }
}

export function createDefaultHistoryConfig(): HistoryConfig {
  return {
    enabled: false,
    retentionDays: 30,
    maxEntries: 500
  }
}

export function createUnknownPermissions(): PermissionSummary {
  return {
    microphone: {
      kind: 'microphone',
      state: 'unknown',
      granted: false,
      canPrompt: false,
      description: '',
      settingsUrl: ''
    },
    accessibility: {
      kind: 'accessibility',
      state: 'unknown',
      granted: false,
      canPrompt: false,
      description: '',
      settingsUrl: ''
    },
    inputMonitoring: {
      kind: 'input_monitoring',
      state: 'unknown',
      granted: false,
      canPrompt: false,
      description: '',
      settingsUrl: ''
    },
    platform: '',
    checkedAt: ''
  }
}

function extractMessage(err: unknown): string {
  if (err && typeof err === 'object' && 'message' in err) {
    return String((err as { message: unknown }).message)
  }
  return String(err ?? 'Unknown error')
}

export const usePreferenceStore = defineStore('preferences', () => {
  const preferences = ref<Preferences>(createDefaultPreferences())
  const prefsLoading = ref(false)
  const prefsSaving = ref(false)
  const prefsError = ref<string | null>(null)
  const prefsSavedAt = ref<string | null>(null)

  const terms = ref<VocabularyTerm[]>([])
  const termsQuery = ref('')
  const termsLoading = ref(false)
  const termsError = ref<string | null>(null)

  const historyConfig = ref<HistoryConfig>(createDefaultHistoryConfig())
  const historyItems = ref<HistoryItem[]>([])
  const historyQuery = ref('')
  const historyLoading = ref(false)
  const historyError = ref<string | null>(null)

  const permissions = ref<PermissionSummary>(createUnknownPermissions())
  const permissionsLoading = ref(false)
  const permissionsError = ref<string | null>(null)

  // 真实设备枚举（经已有 audio/synthesis bridge）与拔出回退状态。
  const inputDevices = ref<AudioDevice[]>([])
  const outputDevices = ref<AudioDevice[]>([])
  const devicesLoading = ref(false)
  const devicesError = ref<string | null>(null)
  const inputDeviceMissing = ref(false)
  const outputDeviceMissing = ref(false)

  // 全局默认文字处理模式版本与读取序号，防晚到加载覆盖用户已保存状态；写入共用 prefsSaving 互斥锁。
  let modeMutationSeq = 0
  let loadPrefsSeq = 0
  let savePrefsSeq = 0

  function beginPrefsWrite(): boolean {
    if (prefsSaving.value) {
      return false
    }
    prefsSaving.value = true
    prefsError.value = null
    return true
  }

  function endPrefsWrite(): void {
    prefsSaving.value = false
  }

  function getModeMutationSeq(): number {
    return modeMutationSeq
  }

  function commitDefaultMode(mode: TextProcessingMode): void {
    const normalized = normalizeTextProcessingMode(mode)
    modeMutationSeq += 1
    preferences.value = {
      ...preferences.value,
      textProcessing: {
        ...preferences.value.textProcessing,
        defaultMode: normalized
      }
    }
  }

  function syncLoadedDefaultMode(mode: string | undefined, startedAtModeSeq: number): void {
    if (modeMutationSeq !== startedAtModeSeq) {
      return
    }
    const normalized = normalizeTextProcessingMode(mode)
    if (preferences.value.textProcessing?.defaultMode === normalized) {
      return
    }
    preferences.value = {
      ...preferences.value,
      textProcessing: {
        ...preferences.value.textProcessing,
        defaultMode: normalized
      }
    }
  }

  async function loadPreferences(): Promise<void> {
    const reqSeq = ++loadPrefsSeq
    const startSaveSeq = savePrefsSeq
    const startModeSeq = modeMutationSeq
    prefsLoading.value = true
    prefsError.value = null
    try {
      const loaded = await getPreferenceBridge().getPreferences()
      if (reqSeq !== loadPrefsSeq) {
        return
      }
      if (savePrefsSeq !== startSaveSeq) {
        return
      }
      const fontSize = applyFontSize(loaded.general?.fontSize)
      const defaultMode =
        modeMutationSeq !== startModeSeq
          ? normalizeTextProcessingMode(preferences.value.textProcessing?.defaultMode)
          : normalizeTextProcessingMode(loaded.textProcessing?.defaultMode)
      const rewriteProtection = normalizeOptionalRewriteProtection(loaded.textProcessing?.rewriteProtection)
      const textProcessing: Preferences['textProcessing'] = {
        ...loaded.textProcessing,
        defaultMode
      }
      if (rewriteProtection) {
        textProcessing.rewriteProtection = rewriteProtection
      } else {
        delete textProcessing.rewriteProtection
      }
      preferences.value = {
        ...loaded,
        general: {
          ...loaded.general,
          fontSize
        },
        audio: {
          ...loaded.audio,
          captionPunctuation: normalizeCaptionPunctuation(loaded.audio?.captionPunctuation)
        },
        textProcessing
      }
    } catch (err) {
      if (reqSeq === loadPrefsSeq) {
        prefsError.value = extractMessage(err)
      }
    } finally {
      if (reqSeq === loadPrefsSeq) {
        prefsLoading.value = false
      }
    }
  }

  async function savePreferences(next: Preferences): Promise<boolean> {
    if (!beginPrefsWrite()) {
      return false
    }
    try {
      const saved = await getPreferenceBridge().savePreferences(next)
      savePrefsSeq += 1
      modeMutationSeq += 1
      const fontSize = applyFontSize(saved.general?.fontSize)
      const rewriteProtection = normalizeOptionalRewriteProtection(saved.textProcessing?.rewriteProtection)
      const textProcessing: Preferences['textProcessing'] = {
        ...saved.textProcessing,
        defaultMode: normalizeTextProcessingMode(saved.textProcessing?.defaultMode)
      }
      if (rewriteProtection) {
        textProcessing.rewriteProtection = rewriteProtection
      } else {
        delete textProcessing.rewriteProtection
      }
      preferences.value = {
        ...saved,
        general: {
          ...saved.general,
          fontSize
        },
        textProcessing
      }
      prefsSavedAt.value = saved.updatedAt || new Date().toISOString()
      return true
    } catch (err) {
      prefsError.value = extractMessage(err)
      return false
    } finally {
      endPrefsWrite()
    }
  }

  async function loadTerms(query = termsQuery.value): Promise<void> {
    termsLoading.value = true
    termsError.value = null
    termsQuery.value = query
    try {
      terms.value = (await getPreferenceBridge().listTerms(query)) ?? []
    } catch (err) {
      termsError.value = extractMessage(err)
    } finally {
      termsLoading.value = false
    }
  }

  async function upsertTerm(term: VocabularyTerm): Promise<VocabularyTerm | null> {
    termsError.value = null
    try {
      const saved = await getPreferenceBridge().upsertTerm(term)
      await loadTerms(termsQuery.value)
      return saved
    } catch (err) {
      termsError.value = extractMessage(err)
      return null
    }
  }

  async function deleteTerm(id: string): Promise<boolean> {
    termsError.value = null
    try {
      await getPreferenceBridge().deleteTerm(id)
      await loadTerms(termsQuery.value)
      return true
    } catch (err) {
      termsError.value = extractMessage(err)
      return false
    }
  }

  async function toggleTerm(id: string, enabled: boolean): Promise<boolean> {
    termsError.value = null
    try {
      const updated = await getPreferenceBridge().toggleTerm(id, enabled)
      terms.value = terms.value.map((t) => (t.id === id ? updated : t))
      return true
    } catch (err) {
      termsError.value = extractMessage(err)
      return false
    }
  }

  async function loadHistory(query = historyQuery.value): Promise<void> {
    historyLoading.value = true
    historyError.value = null
    historyQuery.value = query
    try {
      const [cfg, items] = await Promise.all([
        getPreferenceBridge().getHistoryConfig(),
        getPreferenceBridge().searchHistory(query)
      ])
      historyConfig.value = cfg
      historyItems.value = items ?? []
    } catch (err) {
      historyError.value = extractMessage(err)
    } finally {
      historyLoading.value = false
    }
  }

  async function setHistoryEnabled(enabled: boolean, clearExisting = false): Promise<boolean> {
    historyError.value = null
    try {
      historyConfig.value = await getPreferenceBridge().setHistoryEnabled(enabled, clearExisting)
      historyItems.value = (await getPreferenceBridge().searchHistory(historyQuery.value)) ?? []
      return true
    } catch (err) {
      historyError.value = extractMessage(err)
      return false
    }
  }

  async function setHistoryRetention(retentionDays: number, maxEntries: number): Promise<boolean> {
    historyError.value = null
    try {
      historyConfig.value = await getPreferenceBridge().setHistoryRetention(retentionDays, maxEntries)
      historyItems.value = (await getPreferenceBridge().searchHistory(historyQuery.value)) ?? []
      return true
    } catch (err) {
      historyError.value = extractMessage(err)
      return false
    }
  }

  async function deleteHistoryItem(id: string): Promise<boolean> {
    historyError.value = null
    try {
      await getPreferenceBridge().deleteHistoryItem(id)
      historyItems.value = historyItems.value.filter((item) => item.id !== id)
      return true
    } catch (err) {
      historyError.value = extractMessage(err)
      return false
    }
  }

  async function clearHistory(): Promise<boolean> {
    historyError.value = null
    try {
      await getPreferenceBridge().clearHistory()
      historyItems.value = []
      return true
    } catch (err) {
      historyError.value = extractMessage(err)
      return false
    }
  }

  async function refreshPermissions(): Promise<void> {
    permissionsLoading.value = true
    permissionsError.value = null
    try {
      permissions.value = await getPreferenceBridge().getPermissions()
    } catch (err) {
      permissionsError.value = extractMessage(err)
    } finally {
      permissionsLoading.value = false
    }
  }

  async function openPermissionSettings(kind: PermissionKind): Promise<boolean> {
    permissionsError.value = null
    try {
      await getPreferenceBridge().openSystemPermissionSettings(kind)
      return true
    } catch (err) {
      permissionsError.value = extractMessage(err)
      return false
    }
  }

  /**
   * 枚举真实输入/输出设备并应用已保存选择（重启/打开设置时）。
   * 已保存设备不在枚举中（拔出）时回到系统默认（空串）、标记缺失并通知后端选择默认；
   * 枚举失败（平台不支持）时保持已保存值并记录 devicesError，由界面提示跟随系统。
   */
  async function loadDevices(): Promise<void> {
    devicesLoading.value = true
    devicesError.value = null
    try {
      const [inRes, outRes] = await Promise.allSettled([
        getSpeechBridge().listInputDevices(),
        getSynthesisBridge().listOutputDevices()
      ])

      if (inRes.status === 'fulfilled') {
        inputDevices.value = inRes.value ?? []
        const saved = preferences.value.audio.inputDeviceId
        if (saved && !inputDevices.value.some((d) => d.id === saved)) {
          inputDeviceMissing.value = true
          preferences.value = {
            ...preferences.value,
            audio: { ...preferences.value.audio, inputDeviceId: '' }
          }
          try {
            await getSpeechBridge().selectInputDevice('')
          } catch {
            // 后端本无选择时忽略：前端默认项已生效
          }
        } else {
          inputDeviceMissing.value = false
          if (saved) {
            try {
              await getSpeechBridge().selectInputDevice(saved)
            } catch {
              inputDeviceMissing.value = true
              preferences.value = {
                ...preferences.value,
                audio: { ...preferences.value.audio, inputDeviceId: '' }
              }
            }
          }
        }
      } else {
        devicesError.value = extractMessage(inRes.reason)
      }

      if (outRes.status === 'fulfilled') {
        outputDevices.value = outRes.value ?? []
        const saved = preferences.value.audio.outputDeviceId
        if (saved && !outputDevices.value.some((d) => d.id === saved)) {
          outputDeviceMissing.value = true
          preferences.value = {
            ...preferences.value,
            audio: { ...preferences.value.audio, outputDeviceId: '' }
          }
          try {
            await getSynthesisBridge().selectOutputDevice('')
          } catch {
            // 后端本无选择时忽略
          }
        } else {
          outputDeviceMissing.value = false
          if (saved) {
            try {
              await getSynthesisBridge().selectOutputDevice(saved)
            } catch {
              outputDeviceMissing.value = true
              preferences.value = {
                ...preferences.value,
                audio: { ...preferences.value.audio, outputDeviceId: '' }
              }
            }
          }
        }
      } else if (!devicesError.value) {
        devicesError.value = extractMessage(outRes.reason)
      }
    } finally {
      devicesLoading.value = false
    }
  }

  /**
   * 保存后把设备选择真正应用到后端 audio/synthesis 服务（重启后经 loadDevices 再次应用）。
   * 选择失败（设备已拔出等）时回退系统默认、标记缺失并返回 false。
   */
  async function applyDeviceSelections(inputDeviceId: string, outputDeviceId: string): Promise<boolean> {
    let ok = true
    try {
      await getSpeechBridge().selectInputDevice(inputDeviceId)
      inputDeviceMissing.value = false
    } catch {
      ok = false
      inputDeviceMissing.value = true
      preferences.value = {
        ...preferences.value,
        audio: { ...preferences.value.audio, inputDeviceId: '' }
      }
      try {
        await getSpeechBridge().selectInputDevice('')
      } catch {
        // 忽略默认选择失败
      }
    }
    try {
      await getSynthesisBridge().selectOutputDevice(outputDeviceId)
      outputDeviceMissing.value = false
    } catch {
      ok = false
      outputDeviceMissing.value = true
      preferences.value = {
        ...preferences.value,
        audio: { ...preferences.value.audio, outputDeviceId: '' }
      }
      try {
        await getSynthesisBridge().selectOutputDevice('')
      } catch {
        // 忽略默认选择失败
      }
    }
    return ok
  }

  async function loadAll(): Promise<void> {
    // 先加载偏好再枚举设备/应用已保存选择，保证缺失检测基于已保存值。
    await loadPreferences()
    await Promise.all([loadTerms(), loadHistory(), refreshPermissions(), loadDevices()])
  }

  return {
    preferences,
    prefsLoading,
    prefsSaving,
    prefsError,
    prefsSavedAt,
    terms,
    termsQuery,
    termsLoading,
    termsError,
    historyConfig,
    historyItems,
    historyQuery,
    historyLoading,
    historyError,
    permissions,
    permissionsLoading,
    permissionsError,
    inputDevices,
    outputDevices,
    devicesLoading,
    devicesError,
    inputDeviceMissing,
    outputDeviceMissing,
    loadPreferences,
    savePreferences,
    beginPrefsWrite,
    endPrefsWrite,
    getModeMutationSeq,
    commitDefaultMode,
    syncLoadedDefaultMode,
    loadTerms,
    upsertTerm,
    deleteTerm,
    toggleTerm,
    loadHistory,
    setHistoryEnabled,
    setHistoryRetention,
    deleteHistoryItem,
    clearHistory,
    refreshPermissions,
    openPermissionSettings,
    loadDevices,
    applyDeviceSelections,
    loadAll
  }
})
