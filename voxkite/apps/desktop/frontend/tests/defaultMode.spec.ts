import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '@/router'
import { createDesktopI18n } from '@/locales'
import SettingsPage from '@/pages/SettingsPage.vue'
import DictationPage from '@/pages/DictationPage.vue'
import AppProfilePanel from '@/components/AppProfilePanel.vue'
import { setPreferenceBridge, type PreferenceBridge } from '@/services/preferences'
import { setDictationBridge, type DictationBridge } from '@/services/dictation'
import { setProfileBridge, type ProfileBridge } from '@/services/profiles'
import { setSpeechBridge, type SpeechBridge } from '@/services/speech'
import { setSynthesisBridge, type SynthesisBridge } from '@/services/synthesis'
import { setModelsBridge, type ModelsBridge } from '@/services/models'
import { setRewriteBridge, type RewriteBridge } from '@/services/rewrite'
import { setRuntimeBridge, type RuntimeBridge } from '@/services/runtime'
import { createEmptySnapshot } from '@/stores/runtime'
import { createDefaultHistoryConfig, createDefaultPreferences, usePreferenceStore } from '@/stores/preferences'
import { useDictationStore } from '@/stores/dictation'
import type { DictationConfigView, DictationSessionSnapshot } from '@/types/dictation'
import type { Preferences } from '@/types/preferences'

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function setupEnvironment(initialMode: 'raw' | 'fast' | 'smart' | 'rewrite' = 'fast') {
  const pinia = createPinia()
  setActivePinia(pinia)
  const i18n = createDesktopI18n('zh-CN')

  let backendPrefs: Preferences = {
    ...createDefaultPreferences(),
    textProcessing: { defaultMode: initialMode }
  }

  const prefBridge: PreferenceBridge = {
    getPreferences: vi.fn(async () => JSON.parse(JSON.stringify(backendPrefs))),
    savePreferences: vi.fn(async (next: Preferences) => {
      backendPrefs = JSON.parse(JSON.stringify(next))
      backendPrefs.updatedAt = '2026-12-27T01:00:00Z'
      return JSON.parse(JSON.stringify(backendPrefs))
    }),
    listTerms: vi.fn(async () => []),
    upsertTerm: vi.fn(async (t) => t),
    deleteTerm: vi.fn(async () => {}),
    toggleTerm: vi.fn(async (id, enabled) => ({ id, source: 'a', target: 'b', scope: 'global', caseSensitive: false, enabled })),
    getHistoryConfig: vi.fn(async () => createDefaultHistoryConfig()),
    setHistoryEnabled: vi.fn(async (enabled) => ({ ...createDefaultHistoryConfig(), enabled })),
    setHistoryRetention: vi.fn(async (retentionDays, maxEntries) => ({ ...createDefaultHistoryConfig(), retentionDays, maxEntries })),
    appendHistory: vi.fn(async () => ({ saved: false, skipped: true })),
    searchHistory: vi.fn(async () => []),
    deleteHistoryItem: vi.fn(async () => {}),
    clearHistory: vi.fn(async () => {}),
    getPermissions: vi.fn(async () => ({
      microphone: { kind: 'microphone', state: 'granted', granted: true, canPrompt: false, description: '', settingsUrl: '' },
      accessibility: { kind: 'accessibility', state: 'granted', granted: true, canPrompt: false, description: '', settingsUrl: '' },
      inputMonitoring: { kind: 'input_monitoring', state: 'granted', granted: true, canPrompt: false, description: '', settingsUrl: '' },
      platform: 'darwin/amd64',
      checkedAt: '2026-12-27T00:00:00Z'
    })),
    openSystemPermissionSettings: vi.fn(async () => {})
  }
  setPreferenceBridge(prefBridge)

  const baseSnap: DictationSessionSnapshot = {
    sessionId: '',
    generation: 0,
    state: 'idle',
    textMode: initialMode,
    target: { pid: 0, bundleId: '', appName: '', isEditable: false, isSecureField: false, verified: false },
    deliveryResult: { status: '', clipboardRestored: false, retainedForCopy: false },
    level: 0,
    durationMs: 0,
    updatedAt: '2026-12-27T00:00:00Z'
  }

  const dictationBridge: DictationBridge = {
    getState: vi.fn(async () => baseSnap),
    getConfig: vi.fn(async (): Promise<DictationConfigView> => ({
      hotkey: { pttHotkey: 'RightOption', toggleHotkey: 'Option+Space', pttEnabled: true, toggleEnabled: true },
      textMode: backendPrefs.textProcessing.defaultMode,
      showHud: true,
      conflicts: [],
      permissions: {
        microphone: { kind: 'microphone', state: 'granted', granted: true, canPrompt: false, description: '', settingsUrl: '' },
        accessibility: { kind: 'accessibility', state: 'granted', granted: true, canPrompt: false, description: '', settingsUrl: '' },
        inputMonitoring: { kind: 'input_monitoring', state: 'granted', granted: true, canPrompt: false, description: '', settingsUrl: '' },
        platform: 'darwin/amd64',
        checkedAt: '2026-12-27T00:00:00Z'
      },
      state: baseSnap
    })),
    checkHotkeyConflicts: vi.fn(async () => []),
    updateHotkey: vi.fn(async (req) => ({
      config: {
        pttHotkey: req.pttHotkey,
        toggleHotkey: req.toggleHotkey,
        pttEnabled: req.pttEnabled,
        toggleEnabled: req.toggleEnabled
      },
      conflicts: [],
      saved: true,
      active: true
    })),
    updateMode: vi.fn(async (mode: string) => {
      backendPrefs.textProcessing.defaultMode = mode as Preferences['textProcessing']['defaultMode']
    }),
    startManual: vi.fn(async () => ({ taskId: 't1' })),
    stopManual: vi.fn(async () => baseSnap),
    cancel: vi.fn(async () => {}),
    copyLastResult: vi.fn(async () => ''),
    previewHud: vi.fn(async () => baseSnap),
    hideHudPreview: vi.fn(async () => {}),
    onDictationState: vi.fn(() => () => {})
  }
  setDictationBridge(dictationBridge)

  const speechBridge: SpeechBridge = {
    getPermissionStatus: vi.fn(async () => ({ microphone: 'granted' })),
    listInputDevices: vi.fn(async () => []),
    selectInputDevice: vi.fn(async () => {}),
    startRealtime: vi.fn(async () => ({ taskId: 'trial-1', sessionId: 'trial-1' })),
    stopRealtime: vi.fn(async () => ({ sessionId: 'trial-1', text: 'ok' })),
    cancelRealtime: vi.fn(async () => {}),
    transcribeFile: vi.fn(async () => ({ taskId: 'f1' })),
    submitBatchFiles: vi.fn(async () => ({ batchId: 'b1', total: 0, items: [] })),
    getBatchStatus: vi.fn(async () => ({ batchId: 'b1', status: 'idle', total: 0, completed: 0, failed: 0, items: [] })),
    cancelBatch: vi.fn(async () => {}),
    exportBatchSubtitles: vi.fn(async () => ({ format: 'srt', content: '', filename: 'a.srt', hasTimestamps: false })),
    cancelTask: vi.fn(async () => {}),
    onASRPartial: vi.fn(() => () => {}),
    onASRFinal: vi.fn(() => () => {}),
    onASRCompleted: vi.fn(() => () => {}),
    onBatchProgress: vi.fn(() => () => {}),
    onTaskProgress: vi.fn(() => () => {}),
    onTaskFailed: vi.fn(() => () => {})
  }
  setSpeechBridge(speechBridge)

  const synthesisBridge: SynthesisBridge = {
    listOutputDevices: vi.fn(async () => []),
    selectOutputDevice: vi.fn(async () => {}),
    listVoices: vi.fn(async () => []),
    synthesize: vi.fn(async () => ({ taskId: 'tts-1', state: 'completed', text: '', voice: '', speed: 1, audioPath: '', durationMs: 0 })),
    playAudio: vi.fn(async () => {}),
    stopPlayback: vi.fn(async () => {}),
    onTaskProgress: vi.fn(() => () => {}),
    onTaskCompleted: vi.fn(() => () => {}),
    onTaskFailed: vi.fn(() => () => {})
  }
  setSynthesisBridge(synthesisBridge)

  const modelsBridge: ModelsBridge = {
    listCatalog: vi.fn(async () => []),
    getDiskUsage: vi.fn(async () => ({ totalBytes: 0, cacheDir: '', models: [] })),
    downloadModel: vi.fn(async () => {}),
    cancelDownload: vi.fn(async () => {}),
    verifyModel: vi.fn(async () => ({ id: '', verified: true, message: '' })),
    deleteModel: vi.fn(async () => {}),
    authorizeModel: vi.fn(async () => {}),
    onDownloadProgress: vi.fn(() => () => {})
  }
  setModelsBridge(modelsBridge)

  const rewriteBridge: RewriteBridge = {
    getCapabilities: vi.fn(async () => ({ llmAvailable: true, llmStatus: 'available', llmModelId: 'qwen-local' })),
    rewrite: vi.fn(async () => ({ taskId: 'r1', mode: 'smart', inputText: '', outputText: '', appliedTerms: [] })),
    onTaskProgress: vi.fn(() => () => {}),
    onTaskCompleted: vi.fn(() => () => {}),
    onTaskFailed: vi.fn(() => () => {})
  }
  setRewriteBridge(rewriteBridge)

  const runtimeBridge: RuntimeBridge = {
    getSnapshot: vi.fn(async () => createEmptySnapshot()),
    startManaged: vi.fn(async () => createEmptySnapshot()),
    stopManaged: vi.fn(async () => createEmptySnapshot()),
    restartManaged: vi.fn(async () => createEmptySnapshot()),
    unloadModel: vi.fn(async () => createEmptySnapshot()),
    onSnapshot: vi.fn(() => () => {})
  }
  setRuntimeBridge(runtimeBridge)

  const profileBridge: ProfileBridge = {
    listProfiles: vi.fn(async () => []),
    upsertProfile: vi.fn(async (p) => p),
    deleteProfile: vi.fn(async () => {}),
    toggleProfile: vi.fn(async (id, enabled) => ({ id, appName: '', bundleId: '', textMode: 'fast', enabled })),
    resolveActiveTarget: vi.fn(async () => ({
      matched: false,
      appName: 'Notes',
      bundleId: 'com.apple.Notes',
      textMode: backendPrefs.textProcessing.defaultMode,
      usesLlm: backendPrefs.textProcessing.defaultMode === 'smart' || backendPrefs.textProcessing.defaultMode === 'rewrite',
      fallbackReason: 'no_matching_profile'
    }))
  }
  setProfileBridge(profileBridge)

  return { pinia, i18n, prefBridge, dictationBridge, speechBridge, profileBridge, getBackendPrefs: () => backendPrefs }
}

async function makeRouter(path = '/settings') {
  const router = createRouter({ history: createMemoryHistory(), routes })
  await router.push(path)
  await router.isReady()
  return router
}

describe('D09 默认文字处理模式双向同步与来源说明', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('音频设置保存成功同步到 dictationStore、试说与热键保存，未保存时不提前开启智能模式', async () => {
    const { i18n, speechBridge, dictationBridge } = setupEnvironment('fast')
    const router = await makeRouter('/settings')
    const prefStore = usePreferenceStore()
    const dictationStore = useDictationStore()

    const wrapper = mount(SettingsPage, {
      global: { plugins: [i18n, router] }
    })
    await flushPromises()

    await wrapper.get('#settings-tab-audio').trigger('click')
    await wrapper.get('[data-testid="select-text-mode"]').setValue('smart')
    await flushPromises()

    // 未保存前不得开启智能模式
    expect(prefStore.preferences.textProcessing.defaultMode).toBe('fast')
    expect(dictationStore.textMode).toBe('fast')

    await wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()

    expect(prefStore.preferences.textProcessing.defaultMode).toBe('smart')
    expect(dictationStore.textMode).toBe('smart')

    // 试说应使用新保存的 smart 模式
    await dictationStore.startTrial()
    expect(speechBridge.startRealtime).toHaveBeenCalledWith(expect.objectContaining({ mode: 'smart' }))
    await dictationStore.cancelTrial()

    // 热键保存不应携带旧 fast 覆盖后端
    await dictationStore.saveHotkeyConfig()
    expect(dictationBridge.updateHotkey).toHaveBeenCalledWith(expect.objectContaining({ textMode: 'smart' }))
  })

  it('语音输入页切换模式保存后同步到音频设置，且不冲掉热键并防止后续设置保存覆盖后端', async () => {
    const { i18n, dictationBridge, prefBridge } = setupEnvironment('fast')
    const router = await makeRouter('/dictation')
    const prefStore = usePreferenceStore()
    const dictationStore = useDictationStore()

    const settingsWrapper = mount(SettingsPage, {
      global: { plugins: [i18n, router] }
    })
    const dictationWrapper = mount(DictationPage, {
      global: { plugins: [i18n, router] }
    })
    await flushPromises()

    // 先在语音输入页修改未保存的热键草稿
    dictationStore.hotkey.pttHotkey = 'LeftOption'
    await dictationWrapper.get('[data-testid="dictation-subtab-mode"]').trigger('click')
    await dictationWrapper.get('[data-testid="mode-option-rewrite"]').trigger('click')
    await flushPromises()

    expect(dictationBridge.updateMode).toHaveBeenCalledWith('rewrite')
    expect(dictationBridge.updateHotkey).not.toHaveBeenCalled()
    expect(dictationStore.hotkey.pttHotkey).toBe('LeftOption')
    expect(dictationStore.textMode).toBe('rewrite')
    expect(prefStore.preferences.textProcessing.defaultMode).toBe('rewrite')

    // 音频设置应已同步为 rewrite，且修改其他设置后保存不会把模式覆盖回 fast
    await settingsWrapper.get('#settings-tab-audio').trigger('click')
    expect((settingsWrapper.get('[data-testid="select-text-mode"]').element as HTMLSelectElement).value).toBe('rewrite')
    await settingsWrapper.get('[data-testid="toggle-auto-gain"]').setValue(true)
    await settingsWrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()

    expect(prefBridge.savePreferences).toHaveBeenCalledWith(
      expect.objectContaining({
        textProcessing: { defaultMode: 'rewrite' }
      })
    )
  })

  it('保存失败时回滚/不提前开启智能模式，且错误在界面可见', async () => {
    const { i18n, dictationBridge, prefBridge } = setupEnvironment('fast')
    const router = await makeRouter('/dictation')
    const prefStore = usePreferenceStore()
    const dictationStore = useDictationStore()

    const pending = deferred<void>()
    vi.mocked(dictationBridge.updateMode).mockReturnValueOnce(pending.promise)

    const dictationWrapper = mount(DictationPage, {
      global: { plugins: [i18n, router] }
    })
    await flushPromises()

    await dictationWrapper.get('[data-testid="dictation-subtab-mode"]').trigger('click')
    await dictationWrapper.get('[data-testid="mode-option-smart"]').trigger('click')

    // 请求尚未完成时，不提前开启智能模式
    expect(dictationStore.textMode).toBe('fast')
    expect(prefStore.preferences.textProcessing.defaultMode).toBe('fast')

    pending.reject(new Error('backend rejected smart mode'))
    await flushPromises()

    expect(dictationStore.textMode).toBe('fast')
    expect(prefStore.preferences.textProcessing.defaultMode).toBe('fast')
    expect(dictationStore.error).toContain('backend rejected smart mode')
    expect(dictationWrapper.get('[role="alert"]').text()).toContain('backend rejected smart mode')

    // SettingsPage 保存失败同样不更新已保存模式并展示错误
    vi.mocked(prefBridge.savePreferences).mockRejectedValueOnce(new Error('disk full'))
    const settingsWrapper = mount(SettingsPage, {
      global: { plugins: [i18n, router] }
    })
    await flushPromises()
    await settingsWrapper.get('#settings-tab-audio').trigger('click')
    await settingsWrapper.get('[data-testid="select-text-mode"]').setValue('smart')
    await settingsWrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()

    expect(prefStore.preferences.textProcessing.defaultMode).toBe('fast')
    expect(dictationStore.textMode).toBe('fast')
    expect(settingsWrapper.get('[data-testid="settings-error"]').text()).toContain('disk full')
  })

  it('防重复写入与交叉写：共享写入锁期间禁用重复操作且不并发两次写入', async () => {
    const { i18n, dictationBridge, prefBridge } = setupEnvironment('fast')
    const router = await makeRouter('/dictation')
    const prefStore = usePreferenceStore()
    const dictationStore = useDictationStore()

    const settingsWrapper = mount(SettingsPage, { global: { plugins: [i18n, router] } })
    const dictationWrapper = mount(DictationPage, { global: { plugins: [i18n, router] } })
    await flushPromises()

    await dictationWrapper.get('[data-testid="dictation-subtab-mode"]').trigger('click')
    await settingsWrapper.get('#settings-tab-audio').trigger('click')

    // 1) updateMode 进行中：UI 禁用 ModeSelector 与设置保存按钮，store 阻止并发 updateMode 与 savePreferences
    const pendingMode = deferred<void>()
    vi.mocked(dictationBridge.updateMode).mockReturnValueOnce(pendingMode.promise)

    const p1 = dictationStore.updateMode('smart')
    await flushPromises()

    expect(prefStore.prefsSaving).toBe(true)
    expect(dictationStore.modeSaving).toBe(true)
    expect((dictationWrapper.get('[data-testid="mode-option-rewrite"]').element as HTMLButtonElement).disabled).toBe(true)

    const dupModeResult = await dictationStore.updateMode('raw')
    const crossSaveResult = await prefStore.savePreferences({
      ...createDefaultPreferences(),
      textProcessing: { defaultMode: 'fast' }
    })
    expect(dupModeResult).toBe(false)
    expect(crossSaveResult).toBe(false)
    expect(dictationBridge.updateMode).toHaveBeenCalledTimes(1)
    expect(prefBridge.savePreferences).not.toHaveBeenCalled()

    pendingMode.resolve()
    await p1
    await flushPromises()

    expect(prefStore.prefsSaving).toBe(false)
    expect(dictationStore.modeSaving).toBe(false)
    expect(dictationStore.textMode).toBe('smart')
    expect((settingsWrapper.get('[data-testid="select-text-mode"]').element as HTMLSelectElement).value).toBe('smart')

    // 2) savePreferences 进行中：同样共享写入锁，阻止并发 updateMode 且 ModeSelector 禁用
    const pendingSave = deferred<Preferences>()
    vi.mocked(prefBridge.savePreferences).mockReturnValueOnce(pendingSave.promise)

    await settingsWrapper.get('[data-testid="select-text-mode"]').setValue('rewrite')
    const savePromise = settingsWrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()

    expect(prefStore.prefsSaving).toBe(true)
    expect(dictationStore.modeSaving).toBe(true)
    expect((dictationWrapper.get('[data-testid="mode-option-raw"]').element as HTMLButtonElement).disabled).toBe(true)

    const blockedMode = await dictationStore.updateMode('raw')
    expect(blockedMode).toBe(false)
    expect(dictationBridge.updateMode).toHaveBeenCalledTimes(1)

    pendingSave.resolve({
      ...createDefaultPreferences(),
      textProcessing: { defaultMode: 'rewrite' },
      updatedAt: '2026-12-27T02:00:00Z'
    })
    await savePromise
    await flushPromises()

    expect(prefStore.prefsSaving).toBe(false)
    expect(dictationStore.textMode).toBe('rewrite')
    expect((dictationWrapper.get('[data-testid="mode-option-raw"]').element as HTMLButtonElement).disabled).toBe(false)
  })

  it('第一次保存成功后第二次写失败，保留第一次已成功状态且可重试成功', async () => {
    const { i18n, dictationBridge } = setupEnvironment('fast')
    const router = await makeRouter('/dictation')
    const prefStore = usePreferenceStore()
    const dictationStore = useDictationStore()

    const dictationWrapper = mount(DictationPage, { global: { plugins: [i18n, router] } })
    await flushPromises()
    await dictationWrapper.get('[data-testid="dictation-subtab-mode"]').trigger('click')

    // 第一次切换成功 -> smart
    await dictationWrapper.get('[data-testid="mode-option-smart"]').trigger('click')
    await flushPromises()
    expect(dictationStore.textMode).toBe('smart')
    expect(prefStore.preferences.textProcessing.defaultMode).toBe('smart')

    // 第二次切换失败 -> rewrite 失败，保留 smart 且错误可见
    vi.mocked(dictationBridge.updateMode).mockRejectedValueOnce(new Error('network blip'))
    await dictationWrapper.get('[data-testid="mode-option-rewrite"]').trigger('click')
    await flushPromises()

    expect(dictationStore.textMode).toBe('smart')
    expect(prefStore.preferences.textProcessing.defaultMode).toBe('smart')
    expect(dictationStore.modeSaving).toBe(false)
    expect(dictationStore.error).toContain('network blip')
    expect(dictationWrapper.get('[role="alert"]').text()).toContain('network blip')

    // 重试切换 -> rewrite 成功，错误清除
    await dictationWrapper.get('[data-testid="mode-option-rewrite"]').trigger('click')
    await flushPromises()

    expect(dictationStore.textMode).toBe('rewrite')
    expect(prefStore.preferences.textProcessing.defaultMode).toBe('rewrite')
    expect(dictationStore.error).toBeNull()
  })

  it('晚到的 loadConfig 与 loadPreferences 不得覆盖用户已成功保存的模式', async () => {
    const { dictationBridge, prefBridge } = setupEnvironment('fast')
    const prefStore = usePreferenceStore()
    const dictationStore = useDictationStore()

    const slowConfig = deferred<DictationConfigView>()
    vi.mocked(dictationBridge.getConfig).mockReturnValueOnce(slowConfig.promise)

    const loadCfgPromise = dictationStore.loadConfig()
    await dictationStore.updateMode('smart')
    expect(dictationStore.textMode).toBe('smart')

    slowConfig.resolve({
      hotkey: { pttHotkey: 'RightOption', toggleHotkey: 'Option+Space', pttEnabled: true, toggleEnabled: true },
      textMode: 'fast',
      showHud: true,
      conflicts: [],
      permissions: {
        microphone: { kind: 'microphone', state: 'granted', granted: true, canPrompt: false, description: '', settingsUrl: '' },
        accessibility: { kind: 'accessibility', state: 'granted', granted: true, canPrompt: false, description: '', settingsUrl: '' },
        inputMonitoring: { kind: 'input_monitoring', state: 'granted', granted: true, canPrompt: false, description: '', settingsUrl: '' },
        platform: 'darwin/amd64',
        checkedAt: '2026-12-27T00:00:00Z'
      },
      state: {
        sessionId: '',
        generation: 0,
        state: 'idle',
        textMode: 'fast',
        target: { pid: 0, bundleId: '', appName: '', isEditable: false, isSecureField: false, verified: false },
        deliveryResult: { status: '', clipboardRestored: false, retainedForCopy: false },
        level: 0,
        durationMs: 0,
        updatedAt: '2026-12-27T00:00:00Z'
      }
    })
    await loadCfgPromise
    expect(dictationStore.textMode).toBe('smart')
    expect(prefStore.preferences.textProcessing.defaultMode).toBe('smart')

    // 晚到的 loadPreferences 同样不得覆盖用户已保存的 rewrite
    const slowPrefs = deferred<Preferences>()
    vi.mocked(prefBridge.getPreferences).mockReturnValueOnce(slowPrefs.promise)
    const loadPrefsPromise = prefStore.loadPreferences()
    await dictationStore.updateMode('rewrite')
    slowPrefs.resolve({ ...createDefaultPreferences(), textProcessing: { defaultMode: 'fast' } })
    await loadPrefsPromise

    expect(prefStore.preferences.textProcessing.defaultMode).toBe('rewrite')
    expect(dictationStore.textMode).toBe('rewrite')
  })

  it('中英说明默认模式用于语音输入和新转写，应用规则或转写手选优先，识别不了应用/不可信维持 Fast', async () => {
    const { i18n } = setupEnvironment('fast')
    const router = await makeRouter('/settings')

    const settingsWrapper = mount(SettingsPage, { global: { plugins: [i18n, router] } })
    const dictationWrapper = mount(DictationPage, { global: { plugins: [i18n, router] } })
    await flushPromises()

    await settingsWrapper.get('#settings-tab-audio').trigger('click')
    await dictationWrapper.get('[data-testid="dictation-subtab-mode"]').trigger('click')

    const zhSettingsScope = settingsWrapper.get('[data-testid="settings-text-mode-scope"]').text()
    expect(zhSettingsScope).toContain('语音输入')
    expect(zhSettingsScope).toContain('新转写')
    expect(zhSettingsScope).toContain('优先')
    expect(zhSettingsScope).toContain('Fast')

    const zhDictationDesc = dictationWrapper.get('[data-testid="dictation-mode-desc"]').text()
    expect(zhDictationDesc).toContain('语音输入')
    expect(zhDictationDesc).toContain('新转写')
    expect(zhDictationDesc).toContain('优先')
    expect(zhDictationDesc).toContain('Fast')

    i18n.global.locale.value = 'en'
    await flushPromises()

    const enSettingsScope = settingsWrapper.get('[data-testid="settings-text-mode-scope"]').text()
    expect(enSettingsScope).toContain('dictation')
    expect(enSettingsScope).toContain('transcriptions')
    expect(enSettingsScope).toContain('precedence')
    expect(enSettingsScope).toContain('Fast')

    const enDictationDesc = dictationWrapper.get('[data-testid="dictation-mode-desc"]').text()
    expect(enDictationDesc).toContain('dictation')
    expect(enDictationDesc).toContain('transcriptions')
    expect(enDictationDesc).toContain('precedence')
    expect(enDictationDesc).toContain('Fast')
  })

  it('AppProfilePanel 对 no_matching_profile 不误报强制 Fast，并与未验证目标区分', async () => {
    const { i18n, profileBridge } = setupEnvironment('smart')
    const prefStore = usePreferenceStore()
    prefStore.commitDefaultMode('smart')

    vi.mocked(profileBridge.resolveActiveTarget).mockResolvedValueOnce({
      matched: false,
      appName: 'Notes',
      bundleId: 'com.apple.Notes',
      textMode: 'fast',
      usesLlm: false,
      fallbackReason: 'no_matching_profile'
    })

    const wrapper = mount(AppProfilePanel, { global: { plugins: [i18n] } })
    await flushPromises()

    const resolvedText = wrapper.get('[data-testid="profile-active-resolved"]').text()
    expect(resolvedText).toContain('智能纠错')
    expect(resolvedText).toContain('未匹配应用规则，使用全局默认')
    expect(resolvedText).not.toContain('no_matching_profile')
    expect(resolvedText).not.toContain('未验证')

    // 未验证目标时，明确区分未验证并维持 Fast
    vi.mocked(profileBridge.resolveActiveTarget).mockResolvedValueOnce({
      matched: false,
      appName: '',
      bundleId: '',
      textMode: 'fast',
      usesLlm: false,
      fallbackReason: 'target_unverified'
    })
    const wrapper2 = mount(AppProfilePanel, { global: { plugins: [i18n] } })
    await flushPromises()

    const unverifiedText = wrapper2.get('[data-testid="profile-active-resolved"]').text()
    expect(unverifiedText).toContain('快速纠错')
    expect(unverifiedText).toContain('未验证')
  })
})
