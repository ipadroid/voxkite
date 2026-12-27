import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createDesktopI18n } from '@/locales'
import DictationPage from '@/pages/DictationPage.vue'
import { setDictationBridge, type DictationBridge } from '@/services/dictation'
import { setPreferenceBridge, type PreferenceBridge } from '@/services/preferences'
import { setRewriteBridge, type RewriteBridge } from '@/services/rewrite'
import { setRuntimeBridge, type RuntimeBridge } from '@/services/runtime'
import { setSpeechBridge, type SpeechBridge } from '@/services/speech'
import { createEmptySnapshot } from '@/stores/runtime'
import { useDictationStore } from '@/stores/dictation'
import type {
  DictationConfigView,
  DictationSessionSnapshot,
  VoiceCommands,
  VoicePhraseConfig,
  VoicePhrases,
  WakeStatus
} from '@/types/dictation'
import type { ASRTextEvent } from '@/types/speech'

const mockRouteQuery = vi.hoisted(() => ({ current: {} as Record<string, string> }))

vi.mock('vue-router', () => ({
  useRoute: () => ({ query: mockRouteQuery.current }),
  useRouter: () => ({ push: vi.fn(async () => {}), replace: vi.fn(async () => {}) })
}))

function makeBaseSnapshot(overrides: Partial<DictationSessionSnapshot> = {}): DictationSessionSnapshot {
  return {
    sessionId: 'dict-1-1',
    generation: 1,
    state: 'idle',
    textMode: 'fast',
    target: {
      pid: 100,
      bundleId: 'com.apple.TextEdit',
      appName: 'TextEdit',
      isEditable: true,
      isSecureField: false,
      verified: true
    },
    deliveryResult: {
      status: '',
      clipboardRestored: false,
      retainedForCopy: false
    },
    level: 0,
    durationMs: 0,
    updatedAt: '2026-12-27T00:00:00Z',
    ...overrides
  }
}

function makeConfig(overrides: Partial<DictationConfigView> = {}): DictationConfigView {
  return {
    hotkey: {
      pttHotkey: 'RightOption',
      toggleHotkey: 'Option+Space',
      pttEnabled: true,
      toggleEnabled: true
    },
    textMode: 'fast',
    showHud: true,
    conflicts: [],
    permissions: {
      microphone: {
        kind: 'microphone',
        state: 'granted',
        granted: true,
        canPrompt: false,
        description: '',
        settingsUrl: ''
      },
      accessibility: {
        kind: 'accessibility',
        state: 'granted',
        granted: true,
        canPrompt: false,
        description: '',
        settingsUrl: ''
      },
      inputMonitoring: {
        kind: 'input_monitoring',
        state: 'granted',
        granted: true,
        canPrompt: false,
        description: '',
        settingsUrl: ''
      },
      platform: 'darwin',
      checkedAt: '2026-12-27T00:00:00Z'
    },
    state: makeBaseSnapshot(),
    ...overrides
  }
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function makeDefaultVoicePhrases(): VoicePhrases {
  return {
    zh: { wake: '小助手开始听写', finish: '结束输入', cancel: '取消输入' },
    en: { wake: 'Hello voice assistant', finish: 'Finish dictation', cancel: 'Cancel dictation' }
  }
}

function makeVoicePhraseConfig(overrides: Partial<VoicePhraseConfig> = {}): VoicePhraseConfig {
  const defaults = overrides.defaults ?? makeDefaultVoicePhrases()
  const current = overrides.current ?? {
    zh: { ...defaults.zh },
    en: { ...defaults.en }
  }
  return {
    ...overrides,
    current,
    defaults
  }
}

function makeWakeStatus(overrides: Partial<WakeStatus> = {}): WakeStatus {
  return {
    enabled: false,
    installed: false,
    phase: 'off',
    reason: '',
    zhPhrase: '小助手开始听写',
    enPhrase: 'Hello voice assistant',
    ...overrides
  }
}

interface SetupOptions {
  locale?: 'zh-CN' | 'en'
  config?: DictationConfigView
  wakeStatus?: WakeStatus
  voicePhrases?: VoicePhraseConfig
}

function setupTestDeps(options: SetupOptions = {}) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const i18n = createDesktopI18n(options.locale ?? 'zh-CN')
  const stateListeners: Array<(snap: DictationSessionSnapshot) => void> = []
  const wakeListeners: Array<(status: WakeStatus) => void> = []
  const wakeUnsubscribe = vi.fn()
  const initialWake = options.wakeStatus ?? makeWakeStatus()
  let currentPhraseConfig = options.voicePhrases
    ? makeVoicePhraseConfig(options.voicePhrases)
    : makeVoicePhraseConfig({
        current: {
          zh: {
            wake: initialWake.zhPhrase,
            finish: '结束输入',
            cancel: '取消输入'
          },
          en: {
            wake: initialWake.enPhrase,
            finish: 'Finish dictation',
            cancel: 'Cancel dictation'
          }
        }
      })

  const dictationBridge: DictationBridge = {
    getVoicePhrases: vi.fn(async () => ({
      current: {
        zh: { ...currentPhraseConfig.current.zh },
        en: { ...currentPhraseConfig.current.en }
      },
      defaults: {
        zh: { ...currentPhraseConfig.defaults.zh },
        en: { ...currentPhraseConfig.defaults.en }
      }
    })),
    setVoicePhrases: vi.fn(async (phrases: VoicePhrases) => {
      currentPhraseConfig = {
        current: {
          zh: { ...phrases.zh },
          en: { ...phrases.en }
        },
        defaults: {
          zh: { ...currentPhraseConfig.defaults.zh },
          en: { ...currentPhraseConfig.defaults.en }
        }
      }
      return {
        current: {
          zh: { ...currentPhraseConfig.current.zh },
          en: { ...currentPhraseConfig.current.en }
        },
        defaults: {
          zh: { ...currentPhraseConfig.defaults.zh },
          en: { ...currentPhraseConfig.defaults.en }
        }
      }
    }),
    getWakeStatus: vi.fn(async () => ({ ...initialWake })),
    setWakeEnabled: vi.fn(async (enabled: boolean) => ({
      ...initialWake,
      installed: true,
      enabled,
      phase: enabled ? 'listening' : 'off',
      reason: ''
    })),
    installWakeModel: vi.fn(async () => ({
      ...initialWake,
      installed: false,
      enabled: false,
      phase: 'installing',
      reason: ''
    })),
    cancelWakeInstall: vi.fn(async () => ({
      ...initialWake,
      installed: false,
      enabled: false,
      phase: 'off',
      reason: ''
    })),
    onWakeStatus: vi.fn((handler) => {
      wakeListeners.push(handler)
      return wakeUnsubscribe
    }),
    getState: vi.fn(async () => makeBaseSnapshot()),
    getConfig: vi.fn(async () => options.config ?? makeConfig()),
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
    updateMode: vi.fn(async () => {}),
    startManual: vi.fn(async () => ({ taskId: 'dict-1', sessionId: 'dict-1' })),
    stopManual: vi.fn(async () => makeBaseSnapshot({ state: 'completed' })),
    cancel: vi.fn(async () => {}),
    copyLastResult: vi.fn(async () => ''),
    setVoiceCommands: vi.fn(async () => {}),
    previewHud: vi.fn(async (st) => makeBaseSnapshot({ state: st as DictationSessionSnapshot['state'] })),
    hideHudPreview: vi.fn(async () => {}),
    setShortcutCapture: vi.fn(async () => {}),
    onDictationState: vi.fn((handler) => {
      stateListeners.push(handler)
      return () => {}
    })
  }

  const speechBridge: SpeechBridge = {
    listInputDevices: vi.fn(async () => [{ id: 'mic-1', name: 'Built-in', isDefault: true }]),
    selectInputDevice: vi.fn(async () => {}),
    getPermissionStatus: vi.fn(async () => ({ microphone: 'granted' as const })),
    startMicTest: vi.fn(async () => ({ taskId: 'mic', sessionId: 'mic' })),
    stopMicTest: vi.fn(async () => {}),
    startRealtime: vi.fn(async () => ({ taskId: 'trial-1', sessionId: 'trial-1' })),
    stopRealtime: vi.fn(async (sessionId: string): Promise<ASRTextEvent> => ({
      sessionId,
      generation: 1,
      kind: 'completed',
      revision: 1,
      segmentId: 1,
      text: '',
      rawText: '',
      selectedText: '',
      mode: 'fast'
    })),
    cancelRealtime: vi.fn(async () => {}),
    transcribeFile: vi.fn(async () => ({ taskId: 'f1' })),
    cancelFileTask: vi.fn(async () => {}),
    getFileTaskResult: vi.fn(),
    exportText: vi.fn(async () => {}),
    pickAudioFile: vi.fn(async () => ''),
    pickExportTxtPath: vi.fn(async () => ''),
    onAudioLevel: vi.fn(() => () => {}),
    onASRPartial: vi.fn(() => () => {}),
    onASRFinal: vi.fn(() => () => {}),
    onASRCompleted: vi.fn(() => () => {}),
    onTaskUpdated: vi.fn(() => () => {}),
    onTaskFailed: vi.fn(() => () => {})
  }
  setSpeechBridge(speechBridge)

  const prefBridge: PreferenceBridge = {
    getPreferences: vi.fn(async () => ({
      version: 1,
      general: {},
      audio: {},
      performance: {},
      textProcessing: { defaultMode: 'fast' },
      dictation: {},
      privacy: { saveAudio: false, telemetryEnabled: false, cloudSyncEnabled: false },
      updatedAt: ''
    })),
    savePreferences: vi.fn(),
    listTerms: vi.fn(async () => []),
    upsertTerm: vi.fn(),
    deleteTerm: vi.fn(),
    toggleTerm: vi.fn(),
    getHistoryConfig: vi.fn(async () => ({ enabled: false, retentionDays: 30, maxEntries: 500 })),
    setHistoryEnabled: vi.fn(),
    setHistoryRetention: vi.fn(),
    appendHistory: vi.fn(),
    searchHistory: vi.fn(async () => []),
    deleteHistoryItem: vi.fn(),
    clearHistory: vi.fn(),
    getPermissions: vi.fn(async () => makeConfig().permissions),
    openSystemPermissionSettings: vi.fn(async () => {})
  } as unknown as PreferenceBridge

  const rewriteBridge: RewriteBridge = {
    getCapabilities: vi.fn(async () => ({
      defaultMode: 'fast',
      modes: ['raw', 'fast', 'smart', 'rewrite'],
      styles: [],
      serviceConnected: true,
      llmAvailable: false,
      llmStatus: 'missing'
    })),
    processText: vi.fn(),
    cancelTask: vi.fn()
  }

  const runtimeBridge: RuntimeBridge = {
    connect: vi.fn(),
    snapshot: vi.fn(async () => createEmptySnapshot()),
    capabilities: vi.fn(),
    startManaged: vi.fn(),
    stopManaged: vi.fn(),
    restartManaged: vi.fn(),
    releaseIdleModels: vi.fn(),
    onEvent: vi.fn(() => () => {})
  }

  setDictationBridge(dictationBridge)
  setPreferenceBridge(prefBridge)
  setRewriteBridge(rewriteBridge)
  setRuntimeBridge(runtimeBridge)

  return { pinia, i18n, dictationBridge, wakeListeners, wakeUnsubscribe }
}

function emitWake(listeners: Array<(status: WakeStatus) => void>, status: WakeStatus) {
  for (const fn of [...listeners]) fn(status)
}

function wakeSwitchInput(wrapper: ReturnType<typeof mount>) {
  return wrapper.get('[data-testid="wake-word-switch"]')
}

async function openVoiceCommands(wrapper: ReturnType<typeof mount>) {
  await flushPromises()
  await wrapper.get('[data-testid="dictation-subtab-voice"]').trigger('click')
  await flushPromises()
}

function switchInput(wrapper: ReturnType<typeof mount>) {
  return wrapper.get('[data-testid="voice-commands-switch"]')
}

function optionButton(wrapper: ReturnType<typeof mount>, value: Exclude<VoiceCommands, 'off'>) {
  return wrapper.get('[data-testid="voice-commands-option-' + value + '"]')
}

describe('D09 语音控制设置', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('默认关闭，独立总开关仅一个，关闭时隐藏语言选择与口令且首次开启默认 zh-en', async () => {
    const config = makeConfig()
    delete config.voiceCommands
    delete config.voiceCommandLanguage
    const { pinia, i18n, dictationBridge } = setupTestDeps({ config })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    expect(page.find('[data-testid="voice-commands-panel"]').exists()).toBe(true)
    const checkboxes = page.get('[data-testid="voice-commands-panel"]').findAll('input[type="checkbox"]')
    // 一个「语音指令」总开关 + 一个独立的「唤醒词」开关
    expect(checkboxes).toHaveLength(2)
    expect((switchInput(page).element as HTMLInputElement).checked).toBe(false)
    expect((wakeSwitchInput(page).element as HTMLInputElement).checked).toBe(false)
    expect((wakeSwitchInput(page).element as HTMLInputElement).disabled).toBe(true)
    expect(page.find('[data-testid="wake-word-card"]').exists()).toBe(true)
    expect(page.find('[data-testid="wake-requires-commands"]').exists()).toBe(true)
    expect(page.find('[data-testid="voice-commands-options"]').exists()).toBe(false)
    expect(page.find('[data-testid="voice-commands-phrases"]').exists()).toBe(false)
    expect(page.get('[data-testid="voice-commands-off-hint"]').text()).toContain('关闭')
    expect(useDictationStore().voiceCommands).toBe('off')

    // 首次开启默认选中中英双语 zh-en
    await switchInput(page).setValue(true)
    await flushPromises()
    expect(dictationBridge.setVoiceCommands).toHaveBeenCalledTimes(1)
    expect(dictationBridge.setVoiceCommands).toHaveBeenCalledWith('zh-en')
    expect((switchInput(page).element as HTMLInputElement).checked).toBe(true)
    expect(page.findAll('[data-testid^="voice-commands-option-"]')).toHaveLength(3)
    expect(optionButton(page, 'zh-en').attributes('aria-checked')).toBe('true')
    expect(page.find('[data-testid="voice-commands-phrases-zh"]').exists()).toBe(true)
    expect(page.find('[data-testid="voice-commands-phrases-en"]').exists()).toBe(true)
    page.unmount()
  })

  it('记住上次语言：关闭再开启沿用上次语言，且重开页面按 voiceCommandLanguage 回显记忆', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'off', voiceCommandLanguage: 'en' })
    })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    expect((switchInput(page).element as HTMLInputElement).checked).toBe(false)
    expect(page.find('[data-testid="voice-commands-options"]').exists()).toBe(false)

    // 再次开启应使用后端回显的上次语言 en
    await switchInput(page).setValue(true)
    await flushPromises()
    expect(dictationBridge.setVoiceCommands).toHaveBeenLastCalledWith('en')
    expect(optionButton(page, 'en').attributes('aria-checked')).toBe('true')
    expect(page.find('[data-testid="voice-commands-phrases-zh"]').exists()).toBe(false)
    expect(page.find('[data-testid="voice-commands-phrases-en"]').exists()).toBe(true)

    // 改为中文后关闭再开启，应继续记忆 zh
    await optionButton(page, 'zh').trigger('click')
    await flushPromises()
    expect(dictationBridge.setVoiceCommands).toHaveBeenLastCalledWith('zh')
    expect(optionButton(page, 'zh').attributes('aria-checked')).toBe('true')

    await switchInput(page).setValue(false)
    await flushPromises()
    expect(dictationBridge.setVoiceCommands).toHaveBeenLastCalledWith('off')
    expect((switchInput(page).element as HTMLInputElement).checked).toBe(false)
    expect(page.find('[data-testid="voice-commands-options"]').exists()).toBe(false)
    expect(page.find('[data-testid="voice-commands-phrases"]').exists()).toBe(false)

    await switchInput(page).setValue(true)
    await flushPromises()
    expect(dictationBridge.setVoiceCommands).toHaveBeenLastCalledWith('zh')
    expect(optionButton(page, 'zh').attributes('aria-checked')).toBe('true')
    expect(page.find('[data-testid="voice-commands-phrases-zh"]').exists()).toBe(true)
    expect(page.find('[data-testid="voice-commands-phrases-en"]').exists()).toBe(false)
    expect(dictationBridge.updateHotkey).not.toHaveBeenCalled()
    expect(dictationBridge.updateMode).not.toHaveBeenCalled()
    page.unmount()
  })

  it('开启状态下重开回显已保存语言，并展示对应口令与生效时机说明', async () => {
    for (const [saved, expectZh, expectEn] of [
      ['zh', true, false],
      ['en', false, true],
      ['zh-en', true, true]
    ] as const) {
      const { pinia, i18n } = setupTestDeps({ config: makeConfig({ voiceCommands: saved }) })
      const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
      await openVoiceCommands(page)

      expect((switchInput(page).element as HTMLInputElement).checked).toBe(true)
      expect(optionButton(page, saved).attributes('aria-checked')).toBe('true')
      expect(page.find('[data-testid="voice-commands-phrases-zh"]').exists()).toBe(expectZh)
      expect(page.find('[data-testid="voice-commands-phrases-en"]').exists()).toBe(expectEn)
      if (expectZh) {
        expect(page.get('[data-testid="voice-command-zh-end"]').text()).toContain('结束输入')
        expect(page.get('[data-testid="voice-command-zh-cancel"]').text()).toContain('取消输入')
        expect(page.get('[data-testid="voice-command-zh-cancel"]').text()).toContain('手动复制')
      }
      if (expectEn) {
        expect(page.get('[data-testid="voice-command-en-end"]').text()).toContain('Finish dictation')
        expect(page.get('[data-testid="voice-command-en-end"]').text()).toContain('Stop dictation')
        expect(page.get('[data-testid="voice-command-en-cancel"]').text()).toContain('Cancel dictation')
        expect(page.get('[data-testid="voice-command-en-cancel"]').text()).toContain('手动复制')
      }
      expect(page.get('[data-testid="voice-commands-tips"]').text()).toContain('停顿约 1 秒')
      expect(page.get('[data-testid="voice-commands-tips"]').text()).toContain('切换')
      expect(page.get('[data-testid="voice-commands-tips"]').text()).toContain('听写模型')
      const timing = page.get('[data-testid="voice-commands-next-toggle"]').text()
      expect(timing).toContain('关闭')
      expect(timing).toContain('立刻')
      expect(timing).toContain('下一次切换')
      page.unmount()
    }
  })

  it('保存期间防重入，禁止重复写入开关或语言', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps({ config: makeConfig({ voiceCommands: 'zh' }) })
    const pending = deferred<void>()
    const setVoiceCommands = vi.fn().mockImplementationOnce(() => pending.promise).mockResolvedValue(undefined)
    dictationBridge.setVoiceCommands = setVoiceCommands
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    await optionButton(page, 'en').trigger('click')
    expect(setVoiceCommands).toHaveBeenCalledTimes(1)
    expect(setVoiceCommands).toHaveBeenCalledWith('en')
    expect(page.find('[data-testid="voice-commands-saving"]').exists()).toBe(true)
    expect((switchInput(page).element as HTMLInputElement).disabled).toBe(true)
    expect((optionButton(page, 'zh').element as HTMLButtonElement).disabled).toBe(true)

    expect(await useDictationStore().saveVoiceCommands('zh-en')).toBe(false)
    await optionButton(page, 'zh-en').trigger('click')
    expect(setVoiceCommands).toHaveBeenCalledTimes(1)

    pending.resolve(undefined)
    await flushPromises()
    expect(page.find('[data-testid="voice-commands-saving"]').exists()).toBe(false)
    expect(optionButton(page, 'en').attributes('aria-checked')).toBe('true')
    expect((switchInput(page).element as HTMLInputElement).disabled).toBe(false)
    page.unmount()
  })

  it('读取失败时不误报关闭，重试后只回显已保存状态', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps({ config: makeConfig({ voiceCommands: 'en' }) })
    vi.mocked(dictationBridge.getConfig).mockRejectedValueOnce(new Error('settings unavailable'))
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)
    expect(page.get('[data-testid="dictation-subtab-voice"]').find('svg').exists()).toBe(true)
    expect(page.get('[data-testid="voice-commands-load-error"]').text()).toContain('无法读取')
    expect(page.find('[data-testid="voice-commands-off-hint"]').exists()).toBe(false)
    expect(page.find('[data-testid="voice-commands-switch"]').exists()).toBe(false)
    await page.get('[data-testid="voice-commands-reload"]').trigger('click')
    await flushPromises()
    expect(optionButton(page, 'en').attributes('aria-checked')).toBe('true')
    expect(dictationBridge.setVoiceCommands).not.toHaveBeenCalled()
    page.unmount()
  })

  it('加载完成前禁用开关并显示加载状态，迟到旧配置不覆盖已保存的选择', async () => {
    const configDeferred = deferred<DictationConfigView>()
    const { pinia, i18n, dictationBridge } = setupTestDeps()
    dictationBridge.getConfig = vi.fn(() => configDeferred.promise)
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await flushPromises()
    await page.get('[data-testid="dictation-subtab-voice"]').trigger('click')

    expect(page.find('[data-testid="voice-commands-loading"]').exists()).toBe(true)
    expect((switchInput(page).element as HTMLInputElement).disabled).toBe(true)

    configDeferred.resolve(makeConfig({ voiceCommands: 'en' }))
    await flushPromises()
    expect(page.find('[data-testid="voice-commands-loading"]').exists()).toBe(false)
    expect((switchInput(page).element as HTMLInputElement).checked).toBe(true)
    expect(optionButton(page, 'en').attributes('aria-checked')).toBe('true')
    expect((switchInput(page).element as HTMLInputElement).disabled).toBe(false)

    // 保存期间重新加载，迟到的旧配置响应不得把新选择覆盖回去
    const saveDeferred = deferred<void>()
    const setVoiceCommands = vi.fn(() => saveDeferred.promise)
    dictationBridge.setVoiceCommands = setVoiceCommands
    const lateLoad = deferred<DictationConfigView>()
    dictationBridge.getConfig = vi.fn(() => lateLoad.promise)

    await optionButton(page, 'zh-en').trigger('click')
    expect(setVoiceCommands).toHaveBeenCalledWith('zh-en')

    const store = useDictationStore()
    const loadPromise = store.loadConfig()
    await flushPromises()
    saveDeferred.resolve(undefined)
    await flushPromises()
    expect(store.voiceCommands).toBe('zh-en')

    lateLoad.resolve(makeConfig({ voiceCommands: 'off', voiceCommandLanguage: 'zh' }))
    await loadPromise
    await flushPromises()
    expect(store.voiceCommands).toBe('zh-en')
    expect(optionButton(page, 'zh-en').attributes('aria-checked')).toBe('true')
    page.unmount()
  })

  it('切换语言或关闭开关失败时回滚原状态并保留记忆语言，可重试成功', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps({ config: makeConfig({ voiceCommands: 'zh' }) })
    const setVoiceCommands = vi
      .fn()
      .mockRejectedValueOnce(new Error('disk full'))
      .mockResolvedValueOnce(undefined)
      .mockRejectedValueOnce(new Error('io error'))
      .mockResolvedValueOnce(undefined)
    dictationBridge.setVoiceCommands = setVoiceCommands
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    // 切换语言失败回滚到 zh
    await optionButton(page, 'en').trigger('click')
    await flushPromises()
    expect(useDictationStore().voiceCommands).toBe('zh')
    expect(optionButton(page, 'zh').attributes('aria-checked')).toBe('true')
    const alert = page.get('[data-testid="voice-commands-error"]')
    expect(alert.attributes('role')).toBe('alert')
    expect(alert.text()).toContain('未保存')
    expect(alert.text()).toContain('恢复')

    // 重试切换语言成功
    await page.get('[data-testid="voice-commands-retry"]').trigger('click')
    await flushPromises()
    expect(setVoiceCommands).toHaveBeenCalledTimes(2)
    expect(optionButton(page, 'en').attributes('aria-checked')).toBe('true')
    expect(page.find('[data-testid="voice-commands-error"]').exists()).toBe(false)

    // 关闭总开关失败回滚到 en 且开关仍为开启
    await switchInput(page).setValue(false)
    await flushPromises()
    expect(useDictationStore().voiceCommands).toBe('en')
    expect((switchInput(page).element as HTMLInputElement).checked).toBe(true)
    expect(page.find('[data-testid="voice-commands-error"]').exists()).toBe(true)

    // 重试关闭总开关成功
    await page.get('[data-testid="voice-commands-retry"]').trigger('click')
    await flushPromises()
    expect(setVoiceCommands).toHaveBeenLastCalledWith('off')
    expect(useDictationStore().voiceCommands).toBe('off')
    expect((switchInput(page).element as HTMLInputElement).checked).toBe(false)
    expect(page.find('[data-testid="voice-commands-error"]').exists()).toBe(false)
    page.unmount()
  })

  it('旧服务缺少 setVoiceCommands 时不假报成功，保留原值并提示不支持', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps({ config: makeConfig({ voiceCommands: 'off' }) })
    delete (dictationBridge as { setVoiceCommands?: unknown }).setVoiceCommands
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    await switchInput(page).setValue(true)
    await flushPromises()
    expect(useDictationStore().voiceCommands).toBe('off')
    expect((switchInput(page).element as HTMLInputElement).checked).toBe(false)
    const alert = page.get('[data-testid="voice-commands-error"]')
    expect(alert.text()).toContain('不支持')
    expect(dictationBridge.updateHotkey).not.toHaveBeenCalled()

    const recovered = vi.fn(async () => {})
    dictationBridge.setVoiceCommands = recovered
    await page.get('[data-testid="voice-commands-retry"]').trigger('click')
    await flushPromises()
    expect(recovered).toHaveBeenCalledWith('zh-en')
    expect((switchInput(page).element as HTMLInputElement).checked).toBe(true)
    expect(optionButton(page, 'zh-en').attributes('aria-checked')).toBe('true')
    expect(page.find('[data-testid="voice-commands-error"]').exists()).toBe(false)
    page.unmount()
  })

  it('使用真实已保存热键说明；切换快捷键关闭时仍可关闭语音指令总开关并引导至快捷键设置', async () => {
    const { pinia, i18n } = setupTestDeps({
      config: makeConfig({
        voiceCommands: 'zh',
        hotkey: {
          pttHotkey: 'RightOption',
          toggleHotkey: 'Option+Space',
          pttEnabled: true,
          toggleEnabled: true
        }
      })
    })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    expect(page.get('[data-testid="voice-commands-hotkey-guide"]').text()).toContain('Option + 空格')
    expect(page.get('[data-testid="voice-commands-hotkey-guide"]').text()).toContain('停顿约 1 秒')
    expect(page.find('[data-testid="voice-commands-hotkey-disabled"]').exists()).toBe(false)

    // 未保存的草稿快捷键不能替换已保存的真实快捷键说明
    useDictationStore().hotkey.toggleHotkey = 'Cmd+K'
    await flushPromises()
    expect(page.get('[data-testid="voice-commands-hotkey-guide"]').text()).toContain('Option + 空格')
    expect(page.get('[data-testid="voice-commands-hotkey-guide"]').text()).not.toContain('Cmd + K')
    page.unmount()

    const disabled = setupTestDeps({
      config: makeConfig({
        voiceCommands: 'en',
        hotkey: {
          pttHotkey: 'RightOption',
          toggleHotkey: 'Option+Space',
          pttEnabled: true,
          toggleEnabled: false
        }
      })
    })
    const page2 = mount(DictationPage, { global: { plugins: [disabled.pinia, disabled.i18n] } })
    await openVoiceCommands(page2)
    expect(page2.find('[data-testid="voice-commands-hotkey-guide"]').exists()).toBe(false)
    expect(page2.get('[data-testid="voice-commands-hotkey-disabled"]').text()).toContain('未开启')
    // 切换快捷键关闭时仍能关闭语音指令总开关
    expect((switchInput(page2).element as HTMLInputElement).disabled).toBe(false)
    expect((switchInput(page2).element as HTMLInputElement).checked).toBe(true)
    await switchInput(page2).setValue(false)
    await flushPromises()
    expect(disabled.dictationBridge.setVoiceCommands).toHaveBeenCalledWith('off')
    expect((switchInput(page2).element as HTMLInputElement).checked).toBe(false)

    await page2.get('[data-testid="voice-commands-open-hotkeys"]').trigger('click')
    await flushPromises()
    expect(page2.get('[data-testid="dictation-subtab-hotkeys"]').attributes('aria-selected')).toBe('true')
    expect(page2.find('[data-testid="ptt-recorder"]').exists()).toBe(true)
    page2.unmount()
  })

  it('开启后键盘方向键可在三种语言间切换并持久化', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps({ config: makeConfig({ voiceCommands: 'zh' }) })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    const group = page.get('[data-testid="voice-commands-options"]')
    expect(group.attributes('role')).toBe('radiogroup')
    expect(optionButton(page, 'zh').attributes('tabindex')).toBe('0')
    expect(optionButton(page, 'en').attributes('tabindex')).toBe('-1')

    await optionButton(page, 'zh').trigger('keydown', { key: 'ArrowRight' })
    await flushPromises()
    expect(dictationBridge.setVoiceCommands).toHaveBeenCalledWith('en')
    expect(optionButton(page, 'en').attributes('aria-checked')).toBe('true')

    await optionButton(page, 'en').trigger('keydown', { key: 'End' })
    await flushPromises()
    expect(dictationBridge.setVoiceCommands).toHaveBeenLastCalledWith('zh-en')
    expect(optionButton(page, 'zh-en').attributes('aria-checked')).toBe('true')
    page.unmount()
  })

  it('英文界面提供完整英文文案、口令与错误提示', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps({
      locale: 'en',
      config: makeConfig({ voiceCommands: 'zh-en' })
    })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await flushPromises()
    expect(page.get('[data-testid="dictation-subtab-voice"]').text()).toContain('Voice commands')
    await page.get('[data-testid="dictation-subtab-voice"]').trigger('click')
    await flushPromises()

    expect(page.get('[data-testid="voice-commands-panel"]').text()).toContain('Voice commands')
    expect(optionButton(page, 'zh').text()).toBe('中文')
    expect(optionButton(page, 'en').text()).toBe('English')
    expect(optionButton(page, 'zh-en').text()).toBe('Chinese + English')
    expect(page.get('[data-testid="voice-commands-hotkey-guide"]').text()).toContain('Option + Space')
    expect(page.get('[data-testid="voice-commands-hotkey-guide"]').text()).toContain('pause for about 1 second')
    expect(page.get('[data-testid="voice-command-en-end"]').text()).toContain('Finish dictation')
    expect(page.get('[data-testid="voice-command-en-end"]').text()).toContain('Stop dictation')
    expect(page.get('[data-testid="voice-command-en-cancel"]').text()).toContain('Cancel dictation')
    expect(page.get('[data-testid="voice-commands-tips"]').text()).toContain('toggle dictation')
    expect(page.get('[data-testid="voice-commands-next-toggle"]').text()).toContain('immediately')
    expect(page.get('[data-testid="voice-commands-next-toggle"]').text()).toContain('next toggle recording')

    delete (dictationBridge as { setVoiceCommands?: unknown }).setVoiceCommands
    await optionButton(page, 'en').trigger('click')
    await flushPromises()
    expect(page.get('[data-testid="voice-commands-error"]').text()).toContain('not supported')
    page.unmount()
  })
})

describe('D09 唤醒词控制', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('总开关关闭时唤醒词入口仍在上部显眼可见，展示后端短语、隐私与托盘说明且无旧矛盾文案', async () => {
    const { pinia, i18n } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'off', voiceCommandLanguage: 'zh-en' }),
      wakeStatus: makeWakeStatus({
        installed: true,
        enabled: false,
        phase: 'off',
        zhPhrase: '唤醒风筝',
        enPhrase: 'Wake Voxkite'
      })
    })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    const panel = page.get('[data-testid="voice-commands-panel"]')
    const wakeCard = panel.get('[data-testid="wake-word-card"]')
    const masterRow = panel.get('.voice-master-row')
    // 唤醒词卡片位于面板上部（总开关之前）
    expect(
      wakeCard.element.compareDocumentPosition(masterRow.element) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy()

    expect((wakeSwitchInput(page).element as HTMLInputElement).checked).toBe(false)
    expect((wakeSwitchInput(page).element as HTMLInputElement).disabled).toBe(true)
    expect(page.get('[data-testid="wake-requires-commands"]').text()).toContain('语音指令')

    // 短语来自后端 zhPhrase / enPhrase
    const phrases = page.get('[data-testid="wake-word-phrases"]').text()
    expect(phrases).toContain('唤醒风筝')
    expect(phrases).toContain('Wake Voxkite')

    // 说明文案覆盖常驻麦克风本地检测、记住并随应用恢复、锁屏/朗读暂停、悬浮窗提示再说正文、托盘关闭
    const notes = page.get('[data-testid="wake-word-notes"]').text()
    expect(notes).toContain('常驻')
    expect(notes).toContain('本地')
    expect(notes).toContain('记住')
    expect(notes).toContain('恢复')
    expect(notes).toContain('锁屏')
    expect(notes).toContain('朗读')
    expect(notes).toContain('悬浮窗')
    expect(notes).toContain('托盘')

    // 不再出现旧的“不会在后台监听”矛盾表述
    expect(panel.text()).not.toContain('不会在后台监听')
    page.unmount()
  })

  it('唤醒短语按当前口令语言展示，切换语言即时更新', async () => {
    const { pinia, i18n } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'zh' }),
      wakeStatus: makeWakeStatus({
        installed: true,
        zhPhrase: '你好风筝',
        enPhrase: 'Hey Voxkite'
      })
    })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    expect(page.get('[data-testid="wake-word-phrases"]').text()).toContain('你好风筝')
    expect(page.get('[data-testid="wake-word-phrases"]').text()).not.toContain('Hey Voxkite')

    await optionButton(page, 'en').trigger('click')
    await flushPromises()
    expect(page.get('[data-testid="wake-word-phrases"]').text()).not.toContain('你好风筝')
    expect(page.get('[data-testid="wake-word-phrases"]').text()).toContain('Hey Voxkite')

    await optionButton(page, 'zh-en').trigger('click')
    await flushPromises()
    expect(page.get('[data-testid="wake-word-phrases"]').text()).toContain('你好风筝')
    expect(page.get('[data-testid="wake-word-phrases"]').text()).toContain('Hey Voxkite')
    page.unmount()
  })

  it('关总开关同步关闭唤醒，重开总开关不自动恢复；独立关闭唤醒不影响结束取消口令和快捷键', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'zh-en' }),
      wakeStatus: makeWakeStatus({ installed: true, enabled: false, phase: 'off' })
    })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    // 总开关已开且模型已安装，可以开启唤醒
    expect((wakeSwitchInput(page).element as HTMLInputElement).disabled).toBe(false)
    await wakeSwitchInput(page).setValue(true)
    await flushPromises()
    expect(dictationBridge.setWakeEnabled).toHaveBeenCalledWith(true)
    expect((wakeSwitchInput(page).element as HTMLInputElement).checked).toBe(true)

    // 独立关闭唤醒，不影响结束/取消口令与快捷键
    await wakeSwitchInput(page).setValue(false)
    await flushPromises()
    expect(dictationBridge.setWakeEnabled).toHaveBeenLastCalledWith(false)
    expect((wakeSwitchInput(page).element as HTMLInputElement).checked).toBe(false)
    expect((switchInput(page).element as HTMLInputElement).checked).toBe(true)
    expect(page.find('[data-testid="voice-commands-phrases"]').exists()).toBe(true)
    expect(dictationBridge.updateHotkey).not.toHaveBeenCalled()

    // 再次开启唤醒后关闭总开关 -> 同步关闭唤醒
    await wakeSwitchInput(page).setValue(true)
    await flushPromises()
    expect((wakeSwitchInput(page).element as HTMLInputElement).checked).toBe(true)

    await switchInput(page).setValue(false)
    await flushPromises()
    expect(dictationBridge.setVoiceCommands).toHaveBeenLastCalledWith('off')
    expect((switchInput(page).element as HTMLInputElement).checked).toBe(false)
    expect((wakeSwitchInput(page).element as HTMLInputElement).checked).toBe(false)
    expect((wakeSwitchInput(page).element as HTMLInputElement).disabled).toBe(true)

    // 重开总开关不自动恢复唤醒
    const callsBefore = vi.mocked(dictationBridge.setWakeEnabled!).mock.calls.length
    await switchInput(page).setValue(true)
    await flushPromises()
    expect((switchInput(page).element as HTMLInputElement).checked).toBe(true)
    expect((wakeSwitchInput(page).element as HTMLInputElement).checked).toBe(false)
    expect(vi.mocked(dictationBridge.setWakeEnabled!).mock.calls.length).toBe(callsBefore)
    page.unmount()
  })

  it('模型未安装时下载与开启分开：展示约 31 MB/8 MB，installWakeModel 返回 installing 后走 onWakeStatus 更新', async () => {
    const { pinia, i18n, dictationBridge, wakeListeners } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'zh-en' }),
      wakeStatus: makeWakeStatus({ installed: false, enabled: false, phase: 'off' })
    })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    // 未安装模型时唤醒开关不可开启
    expect((wakeSwitchInput(page).element as HTMLInputElement).disabled).toBe(true)
    const installBtn = page.get('[data-testid="wake-install-btn"]')
    expect(page.get('[data-testid="wake-word-card"]').text()).toContain('31 MB')
    expect(page.get('[data-testid="wake-word-card"]').text()).toContain('8 MB')

    await installBtn.trigger('click')
    await flushPromises()
    expect(dictationBridge.installWakeModel).toHaveBeenCalledTimes(1)
    expect(dictationBridge.setWakeEnabled).not.toHaveBeenCalled()
    expect(page.find('[data-testid="wake-installing"]').exists()).toBe(true)
    expect(page.find('[data-testid="wake-cancel-install-btn"]').exists()).toBe(true)
    expect((wakeSwitchInput(page).element as HTMLInputElement).disabled).toBe(true)

    // 通过 onWakeStatus 推送安装完成，不自动开启唤醒
    emitWake(wakeListeners, makeWakeStatus({ installed: true, enabled: false, phase: 'off' }))
    await flushPromises()
    expect(page.find('[data-testid="wake-installing"]').exists()).toBe(false)
    expect(page.find('[data-testid="wake-install-btn"]').exists()).toBe(false)
    expect((wakeSwitchInput(page).element as HTMLInputElement).checked).toBe(false)
    expect((wakeSwitchInput(page).element as HTMLInputElement).disabled).toBe(false)
    expect(dictationBridge.setWakeEnabled).not.toHaveBeenCalled()
    page.unmount()
  })

  it('已有监听授权但文件损坏时，保留关闭入口并提示先关闭再修复', async () => {
    const { pinia, i18n } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'zh' }),
      wakeStatus: makeWakeStatus({ enabled: true, installed: false, phase: 'error', reason: 'model' })
    })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)
    expect(page.get('[data-testid="wake-word-card"]').text()).toContain('请先关闭唤醒词')
    expect(page.find('[data-testid="wake-install-btn"]').exists()).toBe(false)
    expect((wakeSwitchInput(page).element as HTMLInputElement).disabled).toBe(false)
    page.unmount()
  })

  it('支持取消下载、失败提示和重试，不假报成功', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'zh-en' }),
      wakeStatus: makeWakeStatus({ installed: false, enabled: false, phase: 'off' })
    })
    vi.mocked(dictationBridge.installWakeModel!)
      .mockRejectedValueOnce(new Error('network down'))
      .mockResolvedValueOnce(makeWakeStatus({ installed: false, enabled: false, phase: 'installing' }))
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    await page.get('[data-testid="wake-install-btn"]').trigger('click')
    await flushPromises()
    expect(page.get('[data-testid="wake-error"]').attributes('role')).toBe('alert')
    expect(page.find('[data-testid="wake-installing"]').exists()).toBe(false)
    expect((wakeSwitchInput(page).element as HTMLInputElement).checked).toBe(false)

    // 重试下载进入 installing
    await page.get('[data-testid="wake-retry-btn"]').trigger('click')
    await flushPromises()
    expect(dictationBridge.installWakeModel).toHaveBeenCalledTimes(2)
    expect(page.find('[data-testid="wake-installing"]').exists()).toBe(true)

    // 取消下载
    await page.get('[data-testid="wake-cancel-install-btn"]').trigger('click')
    await flushPromises()
    expect(dictationBridge.cancelWakeInstall).toHaveBeenCalledTimes(1)
    expect(page.find('[data-testid="wake-installing"]').exists()).toBe(false)
    expect((wakeSwitchInput(page).element as HTMLInputElement).checked).toBe(false)
    page.unmount()
  })

  it('旧版服务缺少唤醒桥接时不假报成功，展示不支持提示', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'zh-en' })
    })
    delete (dictationBridge as { getWakeStatus?: unknown }).getWakeStatus
    delete (dictationBridge as { setWakeEnabled?: unknown }).setWakeEnabled
    delete (dictationBridge as { installWakeModel?: unknown }).installWakeModel
    delete (dictationBridge as { cancelWakeInstall?: unknown }).cancelWakeInstall
    delete (dictationBridge as { onWakeStatus?: unknown }).onWakeStatus
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    expect(page.get('[data-testid="wake-error"]').text()).toContain('不支持')
    expect((wakeSwitchInput(page).element as HTMLInputElement).checked).toBe(false)
    expect((wakeSwitchInput(page).element as HTMLInputElement).disabled).toBe(true)
    page.unmount()
  })

  it('展示暂停与错误原因；迟到的 getWakeStatus 不覆盖较新的事件；卸载时清理订阅', async () => {
    const lateStatus = deferred<WakeStatus>()
    const { pinia, i18n, dictationBridge, wakeListeners, wakeUnsubscribe } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'zh-en' })
    })
    dictationBridge.getWakeStatus = vi.fn(() => lateStatus.promise)
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    emitWake(
      wakeListeners,
      makeWakeStatus({ installed: true, enabled: true, phase: 'paused', reason: 'locked' })
    )
    await flushPromises()
    expect(page.get('[data-testid="wake-status-badge"]').text()).toContain('已暂停')
    expect(page.get('[data-testid="wake-reason-text"]').text()).toContain('锁屏')

    // 迟到的旧响应不得覆盖较新的 paused/locked 事件
    lateStatus.resolve(makeWakeStatus({ installed: false, enabled: false, phase: 'off', reason: '' }))
    await flushPromises()
    expect(useDictationStore().wakeStatus?.phase).toBe('paused')
    expect(useDictationStore().wakeStatus?.reason).toBe('locked')

    emitWake(
      wakeListeners,
      makeWakeStatus({ installed: true, enabled: true, phase: 'error', reason: 'permission' })
    )
    await flushPromises()
    expect(page.get('[data-testid="wake-error"]').text()).toContain('权限')

    page.unmount()
    expect(wakeUnsubscribe).toHaveBeenCalledTimes(1)
  })

  it('英文界面提供完整唤醒词文案、状态与下载说明', async () => {
    const { pinia, i18n } = setupTestDeps({
      locale: 'en',
      config: makeConfig({ voiceCommands: 'off', voiceCommandLanguage: 'en' }),
      wakeStatus: makeWakeStatus({
        installed: false,
        enabled: false,
        phase: 'off',
        zhPhrase: '你好风筝',
        enPhrase: 'Hey Voxkite'
      })
    })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    const card = page.get('[data-testid="wake-word-card"]')
    expect(card.text()).toContain('Wake word')
    expect(card.text()).toContain('Hey Voxkite')
    expect(card.text()).not.toContain('你好风筝')
    expect(card.text()).toContain('31 MB')
    expect(card.text()).toContain('8 MB')
    expect(page.get('[data-testid="wake-word-notes"]').text()).toContain('tray')
    expect(page.get('[data-testid="voice-commands-panel"]').text()).not.toContain(
      'No background listening'
    )
    page.unmount()
  })

  it('loadWakeStatus 与主动 onWakeStatus 交叉时 wakeLoading 正确复位为 false', async () => {
    const lateStatus = deferred<WakeStatus>()
    const { pinia, i18n, dictationBridge, wakeListeners } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'zh-en' })
    })
    dictationBridge.getWakeStatus = vi.fn(() => lateStatus.promise)
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    const store = useDictationStore()
    expect(store.wakeLoading).toBe(true)

    emitWake(
      wakeListeners,
      makeWakeStatus({ installed: true, enabled: true, phase: 'listening', reason: '' })
    )
    await flushPromises()

    lateStatus.resolve(makeWakeStatus({ installed: false, enabled: false, phase: 'off', reason: '' }))
    await flushPromises()

    expect(store.wakeLoading).toBe(false)
    expect(store.wakeStatus?.phase).toBe('listening')
    expect((wakeSwitchInput(page).element as HTMLInputElement).disabled).toBe(false)
    page.unmount()
  })
})

describe('D09 自定义唤醒/结束/取消口令', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('默认收起编辑区，按口令语言展示真实自定义短语并在自定义英文结束词后隐藏 Stop dictation 提示', async () => {
    const { pinia, i18n } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'zh-en' }),
      wakeStatus: makeWakeStatus({
        installed: true,
        zhPhrase: '风筝开始听写',
        enPhrase: 'Hey kite start'
      }),
      voicePhrases: makeVoicePhraseConfig({
        current: {
          zh: { wake: '风筝开始听写', finish: '我说完了', cancel: '作废刚才的话' },
          en: { wake: 'Hey kite start', finish: 'Wrap it up', cancel: 'Drop that' }
        }
      })
    })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    expect(page.find('[data-testid="voice-phrase-editor"]').exists()).toBe(false)
    expect(page.get('[data-testid="wake-word-phrases"]').text()).toContain('风筝开始听写')
    expect(page.get('[data-testid="wake-word-phrases"]').text()).toContain('Hey kite start')
    expect(page.get('[data-testid="voice-command-zh-end"]').text()).toContain('我说完了')
    expect(page.get('[data-testid="voice-command-zh-cancel"]').text()).toContain('作废刚才的话')
    expect(page.get('[data-testid="voice-command-en-end"]').text()).toContain('Wrap it up')
    expect(page.get('[data-testid="voice-command-en-end"]').text()).not.toContain('Stop dictation')
    expect(page.get('[data-testid="voice-command-en-cancel"]').text()).toContain('Drop that')
    page.unmount()
  })

  it('支持从唤醒卡片或口令区展开内联编辑，按口令语言显示字段，支持保存与 Esc 取消', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'zh' }),
      wakeStatus: makeWakeStatus({ installed: true })
    })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    await page.get('[data-testid="wake-edit-phrases-btn"]').trigger('click')
    await flushPromises()
    expect(page.find('[data-testid="voice-phrase-editor"]').exists()).toBe(true)
    expect(page.find('[data-testid="phrase-input-zh.wake"]').exists()).toBe(true)
    expect(page.find('[data-testid="phrase-input-zh.finish"]').exists()).toBe(true)
    expect(page.find('[data-testid="phrase-input-zh.cancel"]').exists()).toBe(true)
    expect(page.find('[data-testid="phrase-input-en.wake"]').exists()).toBe(false)

    await page.get('[data-testid="phrase-input-zh.wake"]').setValue('小风筝开始')
    await page.get('[data-testid="phrase-input-zh.finish"]').setValue('结束吧')
    await page.get('[data-testid="voice-phrases-save-btn"]').trigger('click')
    await flushPromises()

    expect(dictationBridge.setVoicePhrases).toHaveBeenCalledTimes(1)
    expect(dictationBridge.setVoicePhrases).toHaveBeenCalledWith({
      zh: { wake: '小风筝开始', finish: '结束吧', cancel: '取消输入' },
      en: { wake: 'Hello voice assistant', finish: 'Finish dictation', cancel: 'Cancel dictation' }
    })
    expect(page.find('[data-testid="voice-phrase-editor"]').exists()).toBe(false)
    expect(page.get('[data-testid="wake-word-phrases"]').text()).toContain('小风筝开始')
    expect(page.get('[data-testid="voice-command-zh-end"]').text()).toContain('结束吧')

    // 再次展开后按 Esc 取消不保存
    await page.get('[data-testid="voice-phrases-edit-btn"]').trigger('click')
    await flushPromises()
    await page.get('[data-testid="phrase-input-zh.wake"]').setValue('不保存的词')
    await page.get('[data-testid="phrase-input-zh.wake"]').trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(page.find('[data-testid="voice-phrase-editor"]').exists()).toBe(false)
    expect(dictationBridge.setVoicePhrases).toHaveBeenCalledTimes(1)
    expect(page.get('[data-testid="wake-word-phrases"]').text()).toContain('小风筝开始')
    page.unmount()
  })

  it('校验失败时定位到对应字段、保留旧值，修正后可保存成功', async () => {
    const defaults = makeDefaultVoicePhrases()
    const { pinia, i18n, dictationBridge } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'zh-en' }),
      wakeStatus: makeWakeStatus({ installed: true })
    })
    vi.mocked(dictationBridge.setVoicePhrases!)
      .mockResolvedValueOnce({
        current: defaults,
        defaults,
        field: 'zh.wake',
        error: 'duplicate'
      })
      .mockResolvedValueOnce({
        current: {
          zh: { ...defaults.zh, wake: '你好小风筝' },
          en: { ...defaults.en }
        },
        defaults
      })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    await page.get('[data-testid="voice-phrases-edit-btn"]').trigger('click')
    await flushPromises()
    await page.get('[data-testid="phrase-input-zh.wake"]').setValue('结束输入')
    await page.get('[data-testid="voice-phrases-save-btn"]').trigger('click')
    await flushPromises()

    expect(page.find('[data-testid="voice-phrase-editor"]').exists()).toBe(true)
    const wakeInput = page.get('[data-testid="phrase-input-zh.wake"]')
    expect(wakeInput.attributes('aria-invalid')).toBe('true')
    expect((wakeInput.element as HTMLInputElement).value).toBe('结束输入')
    expect(page.get('[data-testid="phrase-error-zh.wake"]').text()).toContain('重复')
    expect(page.get('[data-testid="wake-word-phrases"]').text()).toContain('小助手开始听写')

    await wakeInput.setValue('你好小风筝')
    await page.get('[data-testid="voice-phrases-save-btn"]').trigger('click')
    await flushPromises()
    expect(page.find('[data-testid="voice-phrase-editor"]').exists()).toBe(false)
    expect(page.get('[data-testid="wake-word-phrases"]').text()).toContain('你好小风筝')
    page.unmount()
  })

  it('恢复默认仅重置当前可见语言的短语', async () => {
    const defaults = makeDefaultVoicePhrases()
    const { pinia, i18n, dictationBridge } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'en' }),
      wakeStatus: makeWakeStatus({ installed: true }),
      voicePhrases: makeVoicePhraseConfig({
        defaults,
        current: {
          zh: { wake: '保留中文唤醒', finish: '保留中文结束', cancel: '保留中文取消' },
          en: { wake: 'Hey kite', finish: 'Wrap up', cancel: 'Drop it' }
        }
      })
    })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    await page.get('[data-testid="voice-phrases-edit-btn"]').trigger('click')
    await flushPromises()
    await page.get('[data-testid="voice-phrases-reset-btn"]').trigger('click')
    await flushPromises()

    expect(dictationBridge.setVoicePhrases).toHaveBeenCalledWith({
      zh: { wake: '保留中文唤醒', finish: '保留中文结束', cancel: '保留中文取消' },
      en: { wake: 'Hello voice assistant', finish: 'Finish dictation', cancel: 'Cancel dictation' }
    })
    expect(page.get('[data-testid="wake-word-phrases"]').text()).toContain('Hello voice assistant')
    expect(page.get('[data-testid="voice-command-en-end"]').text()).toContain('Finish dictation')
    expect(page.get('[data-testid="voice-command-en-end"]').text()).toContain('Stop dictation')
    page.unmount()
  })

  it('旧版服务缺少自定义口令桥接时不假报成功并提示不支持', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps({
      config: makeConfig({ voiceCommands: 'zh-en' }),
      wakeStatus: makeWakeStatus({ installed: true })
    })
    delete (dictationBridge as { getVoicePhrases?: unknown }).getVoicePhrases
    delete (dictationBridge as { setVoicePhrases?: unknown }).setVoicePhrases
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await openVoiceCommands(page)

    await page.get('[data-testid="voice-phrases-edit-btn"]').trigger('click')
    await flushPromises()
    expect(page.get('[data-testid="voice-phrases-error"]').text()).toContain('不支持')
    expect((page.get('[data-testid="voice-phrases-save-btn"]').element as HTMLButtonElement).disabled).toBe(true)
    page.unmount()
  })
})
