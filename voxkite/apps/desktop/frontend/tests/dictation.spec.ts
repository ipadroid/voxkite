import { flushPromises, mount, shallowMount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createDesktopI18n } from '@/locales'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import DictationHud from '@/components/DictationHud.vue'
import DictionaryTable from '@/components/DictionaryTable.vue'
import HistoryPanel from '@/components/HistoryPanel.vue'
import DictationPage from '@/pages/DictationPage.vue'
import { setDictationBridge, type DictationBridge } from '@/services/dictation'
import { setPreferenceBridge, type PreferenceBridge } from '@/services/preferences'
import { setRewriteBridge, type RewriteBridge } from '@/services/rewrite'
import { setRuntimeBridge, type RuntimeBridge } from '@/services/runtime'
import { setSpeechBridge, type SpeechBridge } from '@/services/speech'
import AppShell from '@/components/AppShell.vue'
import { createEmptySnapshot, useRuntimeStore } from '@/stores/runtime'
import { usePreferenceStore } from '@/stores/preferences'
import { useRewriteStore } from '@/stores/rewrite'
import { formatHotkeyLabel, useDictationStore } from '@/stores/dictation'
import type { ASRTextEvent } from '@/types/speech'
import type { DictationConfigView, DictationSessionSnapshot } from '@/types/dictation'

const mockRouteQuery = vi.hoisted(() => ({ current: {} as Record<string, string> }))

vi.mock('vue-router', () => ({
  useRoute: () => ({ query: mockRouteQuery.current }),
  useRouter: () => ({ push: vi.fn(async () => {}) })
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
    level: 0.35,
    durationMs: 1200,
    updatedAt: '2026-12-13T00:00:00Z',
    ...overrides
  }
}

function setupTestDeps() {
  const pinia = createPinia()
  setActivePinia(pinia)

  const i18n = createDesktopI18n('zh-CN')

  const stateListeners: Array<(snap: DictationSessionSnapshot) => void> = []

  const dictationBridge: DictationBridge = {
    getState: vi.fn(async () => makeBaseSnapshot()),
    getConfig: vi.fn(
      async (): Promise<DictationConfigView> => ({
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
            state: 'denied',
            granted: false,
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
          checkedAt: '2026-12-13T00:00:00Z'
        },
        state: makeBaseSnapshot()
      })
    ),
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
    copyLastResult: vi.fn(async () => 'retained fallback text'),
    previewHud: vi.fn(async (st) =>
      makeBaseSnapshot({
        state: st as DictationSessionSnapshot['state'],
        selectedText: st === 'failed' ? '目标应用已切换，请手动复制' : '',
        deliveryResult:
          st === 'failed'
            ? {
                status: 'blocked',
                method: 'none',
                reason: '前台窗口已切换',
                clipboardRestored: false,
                retainedForCopy: true
              }
            : { status: 'delivered', clipboardRestored: true, retainedForCopy: false }
      })
    ),
    hideHudPreview: vi.fn(async () => {}),
    setShortcutCapture: vi.fn(async () => {}),
    onDictationState: vi.fn((handler) => {
      stateListeners.push(handler)
      return () => {}
    })
  }

  const speechListeners = {
    partial: [] as Array<(ev: ASRTextEvent) => void>,
    final: [] as Array<(ev: ASRTextEvent) => void>,
    completed: [] as Array<(ev: ASRTextEvent) => void>,
    failed: [] as Array<(ev: never) => void>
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
      text: '试用识别文本',
      rawText: '试用识别文本',
      selectedText: '试用识别文本',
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
    onASRPartial: vi.fn((h: (ev: ASRTextEvent) => void) => {
      speechListeners.partial.push(h)
      return () => {}
    }),
    onASRFinal: vi.fn((h: (ev: ASRTextEvent) => void) => {
      speechListeners.final.push(h)
      return () => {}
    }),
    onASRCompleted: vi.fn((h: (ev: ASRTextEvent) => void) => {
      speechListeners.completed.push(h)
      return () => {}
    }),
    onTaskUpdated: vi.fn(() => () => {}),
    onTaskFailed: vi.fn((h: (ev: never) => void) => {
      speechListeners.failed.push(h)
      return () => {}
    })
  }
  setSpeechBridge(speechBridge)

  const prefBridge: PreferenceBridge = {
    getPreferences: vi.fn(),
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
    getPermissions: vi.fn(async () => ({
      microphone: { kind: 'microphone', state: 'granted', granted: true, canPrompt: false, description: '', settingsUrl: '' },
      accessibility: { kind: 'accessibility', state: 'denied', granted: false, canPrompt: false, description: '', settingsUrl: '' },
      inputMonitoring: { kind: 'input_monitoring', state: 'granted', granted: true, canPrompt: false, description: '', settingsUrl: '' },
      platform: 'darwin',
      checkedAt: '2026-12-13T00:00:00Z'
    })),
    openSystemPermissionSettings: vi.fn(async () => {})
  }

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

  return { pinia, i18n, dictationBridge, stateListeners, speechBridge, speechListeners, prefBridge }
}

describe('UI05 DictationPage & UI11 DictationHud', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('renders three tabs and reuses D09 DictionaryTable and HistoryPanel', async () => {
    const { pinia, i18n } = setupTestDeps()
    const wrapper = mount(DictationPage, {
      global: { plugins: [pinia, i18n] }
    })

    await wrapper.find('[data-testid="tab-dictionary"]').trigger('click')
    expect(wrapper.findComponent(DictionaryTable).exists()).toBe(true)

    await wrapper.find('[data-testid="tab-history"]').trigger('click')
    expect(wrapper.findComponent(HistoryPanel).exists()).toBe(true)

    await wrapper.find('[data-testid="tab-general"]').trigger('click')
    expect(wrapper.find('[data-testid="ptt-recorder"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="toggle-recorder"]').exists()).toBe(true)
  })

  it('changes only the General subpanel, keeps the trial alive and cleans it up on a primary tab switch', async () => {
    const { pinia, i18n, speechBridge } = setupTestDeps()
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await flushPromises()
    const trial = page.get('[data-testid="trial-result"]').element
    await page.get('[data-testid="trial-start-btn"]').trigger('click')
    await flushPromises()
    for (const id of ['permissions', 'mode', 'hud', 'hotkeys']) {
      const tab = page.get('[data-testid="dictation-subtab-' + id + '"]')
      await tab.trigger('click')
      expect(tab.attributes('aria-selected')).toBe('true')
      expect(page.get('[data-testid="trial-result"]').element).toBe(trial)
      expect(page.find('[data-testid="trial-stop-btn"]').exists()).toBe(true)
      expect(page.find('[data-testid="save-hotkey-btn"]').exists()).toBe(id === 'hotkeys')
      expect(page.find('[data-style]').exists()).toBe(id === 'hud')
      expect(page.find('[data-testid="dictationModel"]').exists()).toBe(true)
    }
    expect(speechBridge.cancelRealtime).not.toHaveBeenCalled()
    await page.get('[data-testid="tab-history"]').trigger('click')
    expect(speechBridge.cancelRealtime).toHaveBeenCalledTimes(1)
    page.unmount()
  })

  it('detects hotkey duplicate conflict and blocks saving', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps()
    const wrapper = mount(DictationPage, {
      global: { plugins: [pinia, i18n] }
    })
    await flushPromises()

    const store = useDictationStore()
    store.hotkey.pttHotkey = 'Option+Space'
    store.hotkey.toggleHotkey = 'Option+Space'
    store.validateConflictsLocally()
    await flushPromises()

    expect(wrapper.find('[data-testid="hotkey-conflicts"]').exists()).toBe(true)
    const saveBtn = wrapper.find('[data-testid="save-hotkey-btn"]')
    expect((saveBtn.element as HTMLButtonElement).disabled).toBe(true)
    expect(dictationBridge.updateHotkey).not.toHaveBeenCalled()
  })

  it('D01 ShortcutRecorder 右 Option 键帽录入、组合键松开确认并打开后端录入隔离', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps()
    const wrapper = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await flushPromises()
    const store = useDictationStore()

    await wrapper.get('[data-testid="ptt-change-btn"]').trigger('click')
    await flushPromises()
    expect(dictationBridge.setShortcutCapture).toHaveBeenCalledWith(true)

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Alt', location: 2, bubbles: true }))
    window.dispatchEvent(new KeyboardEvent('keyup', { key: 'Alt', location: 2, bubbles: true }))
    await flushPromises()
    expect(store.hotkey.pttHotkey).toBe('RightOption')
    expect(dictationBridge.setShortcutCapture).toHaveBeenCalledWith(false)
    expect(wrapper.get('[data-testid="ptt-caps"]').text()).toContain('右 Option')

    // 组合键：松开主键才确认
    await wrapper.get('[data-testid="toggle-change-btn"]').trigger('click')
    await flushPromises()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Control', bubbles: true }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Shift', ctrlKey: true, bubbles: true }))
    window.dispatchEvent(
      new KeyboardEvent('keydown', { key: ' ', ctrlKey: true, shiftKey: true, bubbles: true })
    )
    await flushPromises()
    // 尚未松开，不应提交
    expect(store.hotkey.toggleHotkey).toBe('Option+Space')
    window.dispatchEvent(
      new KeyboardEvent('keyup', { key: ' ', ctrlKey: true, shiftKey: true, bubbles: true })
    )
    await flushPromises()
    expect(store.hotkey.toggleHotkey).toBe('Ctrl+Shift+Space')
    wrapper.unmount()
  })

  it('D01 ShortcutRecorder Esc 恢复旧键、系统保留组合说明原因、桥接缺失不假成功', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps()
    const wrapper = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await flushPromises()
    const store = useDictationStore()

    await wrapper.get('[data-testid="ptt-change-btn"]').trigger('click')
    await flushPromises()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(store.hotkey.pttHotkey).toBe('RightOption')
    expect(dictationBridge.setShortcutCapture).toHaveBeenCalledWith(false)

    // Cmd+Space 为系统保留：说明原因并保留旧键
    await wrapper.get('[data-testid="toggle-change-btn"]').trigger('click')
    await flushPromises()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Meta', bubbles: true }))
    window.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', metaKey: true, bubbles: true }))
    window.dispatchEvent(new KeyboardEvent('keyup', { key: ' ', metaKey: true, bubbles: true }))
    await flushPromises()
    expect(store.hotkey.toggleHotkey).toBe('Option+Space')
    expect(wrapper.get('[data-testid="toggle-error"]').text()).toContain('聚焦搜索')

    // 桥接缺失：录入隔离不可用时不得进入录入假成功
    ;(dictationBridge as { setShortcutCapture?: unknown }).setShortcutCapture = undefined
    await wrapper.get('[data-testid="ptt-change-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="ptt-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="ptt-cancel-btn"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('试用权限尚未返回时切换页签，迟到的授权不得打开麦克风', async () => {
    const { pinia, i18n, speechBridge } = setupTestDeps()
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await flushPromises()
    let grant!: () => void
    speechBridge.getPermissionStatus = () => new Promise(resolve => {
      grant = () => resolve({ microphone: 'granted' })
    })
    const store = useDictationStore()
    const pending = store.startTrial()
    await page.get('[data-testid="tab-history"]').trigger('click')
    grant()
    await pending
    expect(speechBridge.startRealtime).not.toHaveBeenCalled()
    page.unmount()
  })

  it('试用忽略异源失败，切换页签时取消已开始的录音', async () => {
    const { pinia, i18n, speechBridge, speechListeners } = setupTestDeps()
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await flushPromises()
    const store = useDictationStore()
    await store.startTrial()
    speechListeners.failed[0]({ kind: 'asr.file', taskId: 'other' } as never)
    expect(store.trialState).toBe('recording')
    await page.get('[data-testid="tab-history"]').trigger('click')
    expect(speechBridge.cancelRealtime).toHaveBeenCalledWith('trial-1')
    page.unmount()
  })

  it('录入期间不允许第二个录入器，提前于后端保护期结束', async () => {
    const { pinia, i18n, dictationBridge } = setupTestDeps()
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await flushPromises()
    vi.useFakeTimers()
    try {
      await page.get('[data-testid="ptt-change-btn"]').trigger('click')
      await vi.advanceTimersByTimeAsync(29000)
      expect(dictationBridge.setShortcutCapture).toHaveBeenLastCalledWith(false)
      expect(useDictationStore().shortcutCaptureActive).toBe(false)
    } finally {
      page.unmount()
      vi.useRealTimers()
    }
  })

  it('D01 页内试用经 Speech/ASR 独立会话显示结果且外部投递与剪贴板零写入', async () => {
    const { pinia, i18n, dictationBridge, speechBridge } = setupTestDeps()
    const writeText = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    const wrapper = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await flushPromises()
    expect(speechBridge.startRealtime).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="trial-start-btn"]').trigger('click')
    await flushPromises()
    expect(speechBridge.startRealtime).toHaveBeenCalledWith(
      expect.objectContaining({ deviceId: '', mode: 'fast' })
    )
    expect(dictationBridge.startManual).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="trial-stop-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="trial-result"]').text()).toContain('试用识别文本')
    expect(dictationBridge.startManual).not.toHaveBeenCalled()
    expect(dictationBridge.stopManual).not.toHaveBeenCalled()
    expect(dictationBridge.cancel).not.toHaveBeenCalled()
    expect(dictationBridge.copyLastResult).not.toHaveBeenCalled()
    expect(writeText).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('D01 试用取消后迟到结果丢弃、切页清理且不自动开麦', async () => {
    const { pinia, i18n, speechBridge, speechListeners } = setupTestDeps()
    const wrapper = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await flushPromises()
    await wrapper.get('[data-testid="trial-start-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="trial-cancel-btn"]').trigger('click')
    await flushPromises()
    expect(speechBridge.cancelRealtime).toHaveBeenCalledWith('trial-1')

    for (const h of speechListeners.completed) {
      h({
        sessionId: 'trial-1',
        generation: 1,
        kind: 'completed',
        revision: 2,
        segmentId: 1,
        text: '迟到文本不应出现',
        selectedText: '迟到文本不应出现'
      })
    }
    await flushPromises()
    expect(useDictationStore().trialText).toBe('')
    wrapper.unmount()
  })

  it('D01 试用在全局听写活跃时互斥，权限拒绝与模型缺失不启动并可重试', async () => {
    const { pinia, i18n, speechBridge } = setupTestDeps()
    const wrapper = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await flushPromises()
    useDictationStore().applySnapshot(makeBaseSnapshot({ state: 'recording' }))
    await flushPromises()
    expect((wrapper.get('[data-testid="trial-start-btn"]').element as HTMLButtonElement).disabled).toBe(true)
    expect(speechBridge.startRealtime).not.toHaveBeenCalled()
    wrapper.unmount()

    const second = setupTestDeps()
    second.speechBridge.getPermissionStatus = vi.fn(async () => ({ microphone: 'denied' as const }))
    const w2 = mount(DictationPage, { global: { plugins: [second.pinia, second.i18n] } })
    await flushPromises()
    await w2.get('[data-testid="trial-start-btn"]').trigger('click')
    await flushPromises()
    expect(second.speechBridge.startRealtime).not.toHaveBeenCalled()
    expect(w2.get('[data-testid="trial-error"]').text()).toContain('麦克风')

    const runtime = useRuntimeStore()
    runtime.snapshot.capabilities.asr.status = 'missing'
    second.speechBridge.getPermissionStatus = vi.fn(async () => ({ microphone: 'granted' as const }))
    await flushPromises()
    expect(w2.find('[data-testid="trial-model-missing"]').exists()).toBe(true)
    w2.unmount()
  })

  it('D01 focus=try/shortcut 深链实际聚焦且不自动录音，保留 history/dictionary 深链', async () => {
    const { pinia, i18n, speechBridge } = setupTestDeps()
    mockRouteQuery.current = { tab: 'general', focus: 'try' }
    const host = document.createElement('div')
    document.body.appendChild(host)
    const w1 = mount(DictationPage, { attachTo: host, global: { plugins: [pinia, i18n] } })
    await flushPromises()
    expect((document.activeElement as HTMLElement)?.dataset?.testid).toBe('trial-start-btn')
    expect(speechBridge.startRealtime).not.toHaveBeenCalled()
    w1.unmount()

    const second = setupTestDeps()
    mockRouteQuery.current = { tab: 'general', focus: 'shortcut' }
    const w2 = mount(DictationPage, { attachTo: host, global: { plugins: [second.pinia, second.i18n] } })
    await flushPromises()
    expect((document.activeElement as HTMLElement)?.dataset?.testid).toBe('ptt-change-btn')
    w2.unmount()

    const third = setupTestDeps()
    mockRouteQuery.current = { tab: 'history' }
    const w3 = mount(DictationPage, { global: { plugins: [third.pinia, third.i18n] } })
    await flushPromises()
    expect(w3.findComponent(HistoryPanel).exists()).toBe(true)
    w3.unmount()

    mockRouteQuery.current = { tab: 'dictionary' }
    const fourth = setupTestDeps()
    const w4 = mount(DictationPage, { global: { plugins: [fourth.pinia, fourth.i18n] } })
    await flushPromises()
    expect(w4.findComponent(DictionaryTable).exists()).toBe(true)
    w4.unmount()
    mockRouteQuery.current = {}
    host.remove()
  })

  it('renders all UI11 HUD states and exposes copy button on blocked delivery', async () => {
    const { i18n } = setupTestDeps()
    const states: DictationSessionSnapshot['state'][] = [
      'preparing',
      'recording',
      'finalizing',
      'rewriting',
      'delivering',
      'completed',
      'failed',
      'cancelled'
    ]

    for (const st of states) {
      const snap = makeBaseSnapshot({
        state: st,
        selectedText: st === 'failed' ? '未自动投递的文本内容' : '',
        deliveryResult:
          st === 'failed'
            ? {
                status: 'blocked',
                method: 'none',
                reason: '检测到密码框，禁止自动投递',
                clipboardRestored: false,
                retainedForCopy: true
              }
            : { status: 'delivered', clipboardRestored: true, retainedForCopy: false },
        error: st === 'failed' ? { code: 'DELIVERY_BLOCKED', message: '检测到密码框，禁止自动投递', retryable: false } : undefined
      })

      const hud = mount(DictationHud, {
        props: {
          snapshot: snap,
          retainedText: st === 'failed' ? '未自动投递的文本内容' : '',
          visible: true
        },
        global: { plugins: [i18n] }
      })

      expect(hud.find('[data-testid="dictation-hud"]').attributes('data-state')).toBe(st)
      if (st === 'failed') {
        expect(hud.find('[data-testid="hud-retained-text"]').text()).toContain('未自动投递的文本内容')
        const copyBtn = hud.find('[data-testid="hud-copy-btn"]')
        expect(copyBtn.exists()).toBe(true)
        await copyBtn.trigger('click')
        expect(hud.emitted('copy')?.[0]).toEqual(['未自动投递的文本内容'])
      }
    }
  })

  it('only confirms delivery when the target reports success', async () => {
    const { i18n } = setupTestDeps()
    for (const status of ['unknown', 'failed', 'blocked', 'delivered'] as const) {
      const snapshot = makeBaseSnapshot({
        state: 'completed', selectedText: 'hello',
        deliveryResult: { status, clipboardRestored: true, retainedForCopy: status === 'blocked' }
      })
      const hud = mount(DictationHud, {
        props: { snapshot, retainedText: '', visible: true },
        global: { plugins: [i18n] }
      })
      expect(hud.findAll('span').some(el => el.text() === '已输入')).toBe(status === 'delivered')
      if (status === 'blocked') expect(hud.text()).toContain('没有输入到目标应用。文字已保留。')
      hud.unmount()
    }
  })

  it('AppShell does not duplicate HUD in main window but keeps retained copy entry', async () => {
    const { pinia, i18n, stateListeners } = setupTestDeps()
    const wrapper = shallowMount(AppShell, {
      global: {
        plugins: [pinia, i18n],
        stubs: {
          SidebarNav: true,
          ServiceControlDialog: true,
          OnboardingWizard: true
        }
      }
    })
    await flushPromises()

    // 录音中：真实会话由原生非激活 NSPanel 显示，主窗口不得再渲染一份 DictationHud。
    const recording = makeBaseSnapshot({ state: 'recording', partialText: '预览文本' })
    for (const listener of stateListeners) listener(recording)
    await flushPromises()
    expect(wrapper.findComponent(DictationHud).exists()).toBe(false)
    expect(wrapper.find('[data-testid="dictation-hud"]').exists()).toBe(false)

    // 投递受阻终态：仍保留显式复制入口（页脚紧凑按钮，不构成重复 HUD）。
    const blocked = makeBaseSnapshot({
      state: 'failed',
      selectedText: '仅保留供复制的文本',
      deliveryResult: {
        status: 'blocked',
        method: 'none',
        reason: '目标已切换',
        clipboardRestored: false,
        retainedForCopy: true
      }
    })
    for (const listener of stateListeners) listener(blocked)
    await flushPromises()
    const copyBtn = wrapper.find('[data-testid="app-copy-retained-btn"]')
    expect(copyBtn.exists()).toBe(true)
    await copyBtn.trigger('click')
    expect(wrapper.findComponent(DictationHud).exists()).toBe(false)
  })

  it('D01 DictationPage 卸载不切断 AppShell 全局听写订阅，切页后状态仍更新', async () => {
    const { pinia, i18n, stateListeners } = setupTestDeps()
    shallowMount(AppShell, {
      global: {
        plugins: [pinia, i18n],
        stubs: { SidebarNav: true, ServiceControlDialog: true, OnboardingWizard: true }
      }
    })
    const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
    await flushPromises()
    const store = useDictationStore()
    const listenersAfterMount = stateListeners.length
    page.unmount()
    const blocked = makeBaseSnapshot({
      state: 'failed',
      selectedText: '切页后仍保留的文本',
      deliveryResult: { status: 'blocked', method: 'none', reason: '目标已切换', clipboardRestored: false, retainedForCopy: true }
    })
    for (const listener of stateListeners) listener(blocked)
    await flushPromises()
    expect(stateListeners.length).toBe(listenersAfterMount)
    expect(store.snapshot.state).toBe('failed')
    expect(store.retainedText).toBe('切页后仍保留的文本')
  })

  it('D01 受阻结果仅显式点击复制，成功短反馈，失败保留可手动复制文本', async () => {
    const { pinia, i18n, stateListeners } = setupTestDeps()
    const writeText = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    const wrapper = shallowMount(AppShell, {
      global: {
        plugins: [pinia, i18n],
        stubs: { SidebarNav: true, ServiceControlDialog: true, OnboardingWizard: true }
      }
    })
    await flushPromises()
    const blocked = makeBaseSnapshot({
      state: 'failed',
      selectedText: '仅显式复制文本',
      deliveryResult: { status: 'blocked', method: 'none', reason: '目标已切换', clipboardRestored: false, retainedForCopy: true }
    })
    for (const listener of stateListeners) listener(blocked)
    await flushPromises()
    expect(writeText).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="app-copy-retained-btn"]').trigger('click')
    await flushPromises()
    expect(writeText).toHaveBeenCalledWith('仅显式复制文本')
    expect(wrapper.get('[data-testid="app-copy-notice"]').text()).toContain('已复制')

    writeText.mockRejectedValueOnce(new Error('clipboard denied'))
    await wrapper.get('[data-testid="app-copy-retained-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="app-copy-failed-text"]').text()).toContain('仅显式复制文本')
    for (const listener of stateListeners) listener(makeBaseSnapshot({ sessionId: '', state: 'idle', generation: 0 }))
    await flushPromises()
    expect(wrapper.find('[data-testid="app-copy-failed-text"]').exists()).toBe(false)
  })
})

it('悬浮窗默认极简胶囊，独立保存和预览，失败保留原选择', async () => {
  const { pinia, i18n, dictationBridge } = setupTestDeps()
  dictationBridge.setHudStyle = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error('disk'))
  const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
  await flushPromises()
  await page.get('[data-testid="dictation-subtab-hud"]').trigger('click')
  expect(page.findAll('[data-style]')).toHaveLength(4)
  expect(page.get('[data-style="capsule"]').attributes('aria-pressed')).toBe('true')
  await page.get('[data-style="ink"]').trigger('click')
  await flushPromises()
  expect(dictationBridge.setHudStyle).toHaveBeenCalledWith('ink')
  expect(dictationBridge.previewHud).toHaveBeenCalledWith('recording')
  await page.get('[data-style="blue"]').trigger('click')
  await flushPromises()
  expect(page.get('[data-style="ink"]').attributes('aria-pressed')).toBe('true')
  expect(dictationBridge.updateHotkey).not.toHaveBeenCalled()
  page.unmount()
})

it('shows readable key names without changing shortcut codes', () => {
  expect(formatHotkeyLabel('Option+Space')).toBe('Option + 空格')
  expect(formatHotkeyLabel('Option+Space', 'en')).toBe('Option + Space')
  expect(formatHotkeyLabel('RightOption', 'en')).toBe('Right Option')
})

it('D03 语音输入模式选择处显示轻量模型提示，不把 available 当 loaded，区分已加载/按需等待/缺失/外部未知', async () => {
  const { pinia, i18n } = setupTestDeps()
  const runtime = useRuntimeStore()
  const dictationStore = useDictationStore()

  // 1. available 但 models 中无 LOADED/READY -> 按需加载可能等待，不能显示已加载
  runtime.applySnapshot({
    ...createEmptySnapshot(),
    connState: 'connected',
    ownership: 'managed',
    healthy: true,
    ready: true,
    capabilities: {
      ...createEmptySnapshot().capabilities,
      text: { task: 'text', status: 'available', modelId: 'qwen3-0.6b-q4-k-m' }
    },
    models: []
  })

  const page = mount(DictationPage, { global: { plugins: [pinia, i18n] } })
  await flushPromises()
  useRewriteStore().capabilities = {
    ...useRewriteStore().capabilities,
    serviceConnected: true,
    llmAvailable: true,
    llmStatus: 'available',
    llmModelId: 'qwen3-0.6b-q4-k-m'
  }
  dictationStore.textMode = 'smart'
  await page.get('[data-testid="dictation-subtab-mode"]').trigger('click')
  await flushPromises()

  const hint = page.get('[data-testid="rewrite-model-hint"]')
  expect(hint.text()).toContain('qwen3-0.6b-q4-k-m')
  expect(hint.text()).toContain('首次使用时按需加载')
  expect(hint.text()).not.toContain('未加载')
  expect(hint.text()).not.toContain('已加载')

  // 2. models 中状态为 LOADED -> 显示已加载
  runtime.applySnapshot({
    ...runtime.snapshot,
    models: [
      {
        id: 'qwen3-0.6b-q4-k-m',
        version: '1.0.0',
        provider: 'llamacpp',
        task: 'llm',
        verification: 'verified',
        capabilities: ['text'],
        state: 'LOADED',
        refCount: 0
      }
    ]
  })
  await flushPromises()
  expect(page.get('[data-testid="rewrite-model-hint"]').text()).toContain('已加载')

  // 3. 缺失或不可用 -> 提示保留原文/回退
  runtime.applySnapshot({
    ...runtime.snapshot,
    models: [],
    capabilities: {
      ...runtime.snapshot.capabilities,
      text: { task: 'text', status: 'missing' }
    }
  })
  await flushPromises()
  expect(page.get('[data-testid="rewrite-model-hint"]').text()).toContain('保留原文')

  // 4. 外部服务 -> 状态未知，且不用本机偏好冒充远程型号
  usePreferenceStore().preferences.audio.llmModel = 'local-only-q8'
  runtime.applySnapshot({
    ...createEmptySnapshot(),
    connState: 'connected',
    ownership: 'external',
    healthy: true,
    ready: true,
    capabilities: {
      ...createEmptySnapshot().capabilities,
      text: { task: 'text', status: 'available' }
    }
  })
  await flushPromises()
  expect(page.get('[data-testid="rewrite-model-hint"]').text()).toContain('未知')
  expect(page.get('[data-testid="rewrite-model-hint"]').text()).not.toContain('local-only-q8')

  // 5. fast 模式不显示
  dictationStore.textMode = 'fast'
  await flushPromises()
  expect(page.find('[data-testid="rewrite-model-hint"]').exists()).toBe(false)

  page.unmount()
})

it('D07 /dictation?focus=voice 自动切换到语音控制子页签', async () => {
  const { pinia, i18n } = setupTestDeps()
  mockRouteQuery.current = { focus: 'voice' }
  const page = mount(DictationPage, {
    global: { plugins: [pinia, i18n] }
  })
  await flushPromises()

  expect(page.find('[data-testid="dictation-subtab-voice"]').attributes('aria-selected')).toBe('true')
  page.unmount()
  mockRouteQuery.current = {}
})
