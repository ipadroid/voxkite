import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createI18n } from 'vue-i18n'
import AsrPage from '@/pages/AsrPage.vue'
import TtsPage from '@/pages/TtsPage.vue'
import DictationPage from '@/pages/DictationPage.vue'
import { setSpeechBridge, type SpeechBridge } from '@/services/speech'
import { setBatchBridge, type BatchBridge } from '@/services/batch'
import { setSynthesisBridge, type SynthesisBridge } from '@/services/synthesis'
import { setSelectionTTSBridge, type SelectionTTSBridge } from '@/services/selectionTts'
import { setDictationBridge, type DictationBridge } from '@/services/dictation'
import { setProfileBridge, type ProfileBridge } from '@/services/profiles'
import { setPreferenceBridge, type PreferenceBridge } from '@/services/preferences'
import { setRewriteBridge, type RewriteBridge } from '@/services/rewrite'
import type { BatchQueueSnapshot } from '@/types/speech'
import { useSelectionTtsStore } from '@/stores/selectionTts'
import type { SelectionTTSSnapshot } from '@/types/synthesis'

function createTestI18n(locale = 'zh-CN') {
  return createI18n({
    legacy: false,
    locale,
    messages: { 'zh-CN': {}, en: {} }
  })
}

function deferred<T>() {
  let resolve!: (v: T) => void
  let reject!: (e: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function selSnap(overrides: Partial<SelectionTTSSnapshot> = {}): SelectionTTSSnapshot {
  return {
    state: 'idle',
    charCount: 0,
    clipboardRestored: false,
    updatedAt: '2026-12-13T00:00:00.000Z',
    ...overrides
  }
}

function createTestRouter() {
  return createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/models', component: { template: '<div />' } }
    ]
  })
}

function setupBasicSpeechBridge(): SpeechBridge {
  return {
    listInputDevices: vi.fn().mockResolvedValue([]),
    selectInputDevice: vi.fn().mockResolvedValue(undefined),
    getPermissionStatus: vi.fn().mockResolvedValue({ microphone: 'granted' }),
    startMicTest: vi.fn().mockResolvedValue({ taskId: 'm1' }),
    stopMicTest: vi.fn().mockResolvedValue(undefined),
    startRealtime: vi.fn().mockResolvedValue({ taskId: 'r1', sessionId: 's1' }),
    stopRealtime: vi.fn().mockResolvedValue({
      sessionId: 's1',
      generation: 1,
      kind: 'completed',
      revision: 0,
      segmentId: 0,
      text: ''
    }),
    cancelRealtime: vi.fn().mockResolvedValue(undefined),
    transcribeFile: vi.fn().mockResolvedValue({ taskId: 'f1' }),
    cancelFileTask: vi.fn().mockResolvedValue(undefined),
    getFileTaskResult: vi.fn(),
    exportText: vi.fn().mockResolvedValue(undefined),
    pickAudioFile: vi.fn().mockResolvedValue(''),
    pickExportTxtPath: vi.fn().mockResolvedValue(''),
    onAudioLevel: vi.fn().mockReturnValue(() => {}),
    onASRPartial: vi.fn().mockReturnValue(() => {}),
    onASRFinal: vi.fn().mockReturnValue(() => {}),
    onASRCompleted: vi.fn().mockReturnValue(() => {}),
    onTaskUpdated: vi.fn().mockReturnValue(() => {}),
    onTaskFailed: vi.fn().mockReturnValue(() => {})
  }
}

describe('D12 批量转写、字幕导出、划词朗读与应用 Profile', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('AsrPage 批量转写支持空态、无时间戳禁用 SRT/VTT 与真实时间戳导出', async () => {
    setSpeechBridge(setupBasicSpeechBridge())

    let queueState: BatchQueueSnapshot = {
      running: false,
      maxConcurrency: 1,
      totalCount: 0,
      pendingCount: 0,
      activeCount: 0,
      completedCount: 0,
      failedCount: 0,
      canceledCount: 0,
      items: [],
      updatedAt: ''
    }

    const batchBridge: BatchBridge = {
      enqueueFiles: vi.fn().mockImplementation(async () => queueState),
      getQueue: vi.fn().mockImplementation(async () => queueState),
      cancelItem: vi.fn().mockResolvedValue(undefined),
      cancelAll: vi.fn().mockResolvedValue(undefined),
      retryItem: vi.fn().mockResolvedValue(undefined),
      removeItem: vi.fn().mockResolvedValue(undefined),
      clearCompleted: vi.fn().mockResolvedValue(queueState),
      formatItemSubtitle: vi.fn(),
      exportItemSubtitle: vi.fn().mockResolvedValue({
        outputPath: '/tmp/sample.srt',
        format: 'srt',
        bytesWritten: 64,
        hasRealTimestamps: true
      }),
      exportBatchSubtitles: vi.fn().mockResolvedValue([]),
      pickMediaFiles: vi.fn().mockResolvedValue(['/tmp/a.m4a', '/tmp/b.wav']),
      pickSubtitleSavePath: vi.fn().mockResolvedValue('/tmp/sample.srt'),
      pickExportDirectory: vi.fn().mockResolvedValue('/tmp'),
      onBatchUpdated: vi.fn().mockReturnValue(() => {})
    }
    setBatchBridge(batchBridge)

    const router = createTestRouter()
    const wrapper = mount(AsrPage, {
      global: { plugins: [router, createTestI18n()] }
    })

    await wrapper.find('[data-testid="tab-batch"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="batch-empty-state"]').exists()).toBe(true)

    // 模拟入队两个已完成项：1 项无真实时间戳，1 项有真实时间戳
    queueState = {
      running: false,
      maxConcurrency: 1,
      totalCount: 2,
      pendingCount: 0,
      activeCount: 0,
      completedCount: 2,
      failedCount: 0,
      canceledCount: 0,
      updatedAt: '',
      items: [
        {
          id: 'batch-1',
          filePath: '/tmp/no_ts.wav',
          fileName: 'no_ts.wav',
          fileSize: 1024,
          model: 'sensevoice-int8',
          mode: 'fast',
          status: 'completed',
          progress: 100,
          decoded: false,
          hasRealTimestamps: false,
          createdAt: '',
          updatedAt: '',
          result: {
            taskId: 't1',
            filePath: '/tmp/no_ts.wav',
            rawText: '无时间戳文本',
            selectedText: '无时间戳文本',
            mode: 'fast',
            segments: [],
            warnings: []
          }
        },
        {
          id: 'batch-2',
          filePath: '/tmp/real_ts.m4a',
          fileName: 'real_ts.m4a',
          fileSize: 2048,
          model: 'sensevoice-int8',
          mode: 'fast',
          status: 'completed',
          progress: 100,
          decoded: true,
          hasRealTimestamps: true,
          createdAt: '',
          updatedAt: '',
          result: {
            taskId: 't2',
            filePath: '/tmp/real_ts.m4a',
            rawText: '你好世界',
            selectedText: '你好世界',
            mode: 'fast',
            segments: [{ segmentId: 1, revision: 1, startSample: 0, endSample: 16000, startMs: 0, endMs: 1000, text: '你好世界' }],
            warnings: []
          }
        }
      ]
    }
    await wrapper.find('[data-testid="btn-batch-add"]').trigger('click')
    await flushPromises()

    // 选中无真实时间戳项，SRT/VTT 必须禁用且显示提示
    await wrapper.find('[data-testid="batch-item-batch-1"] button').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="no-timestamps-hint"]').exists()).toBe(true)
    expect((wrapper.find('[data-testid="btn-export-srt"]').element as HTMLButtonElement).disabled).toBe(true)
    expect((wrapper.find('[data-testid="btn-export-vtt"]').element as HTMLButtonElement).disabled).toBe(true)
    expect((wrapper.find('[data-testid="btn-export-txt"]').element as HTMLButtonElement).disabled).toBe(false)

    // 选中含真实时间戳项，SRT 可导出
    await wrapper.find('[data-testid="batch-item-batch-2"] button').trigger('click')
    await flushPromises()
    expect((wrapper.find('[data-testid="btn-export-srt"]').element as HTMLButtonElement).disabled).toBe(false)
    await wrapper.find('[data-testid="btn-export-srt"]').trigger('click')
    await flushPromises()
    expect(batchBridge.exportItemSubtitle).toHaveBeenCalledWith('batch-2', 'srt', '/tmp/sample.srt')
    expect(wrapper.find('[data-testid="batch-notice-banner"]').text()).toContain('/tmp/sample.srt')
  })

  it.each([
    { locale: 'zh-CN', rawSectionLabel: '原文', expectedHint: '时间戳缺失或不完整，无法导出字幕。仍可导出 TXT。', expectedBadge: '时间戳不完整' },
    { locale: 'en', rawSectionLabel: 'Original', expectedHint: 'Missing or incomplete timestamps for subtitles. Export TXT instead.', expectedBadge: 'Incomplete timestamps' }
  ])('AsrPage 混合时间轴段仅按后端标记禁用字幕、隐藏无效时间轴且保留全部文字 ($locale)', async ({ locale, rawSectionLabel, expectedHint, expectedBadge }) => {
    setSpeechBridge(setupBasicSpeechBridge())
    const queueState: BatchQueueSnapshot = {
      running: false,
      maxConcurrency: 1,
      totalCount: 1,
      pendingCount: 0,
      activeCount: 0,
      completedCount: 1,
      failedCount: 0,
      canceledCount: 0,
      updatedAt: '',
      items: [
        {
          id: 'batch-mixed',
          filePath: '/tmp/mixed.wav',
          fileName: 'mixed.wav',
          fileSize: 1024,
          model: 'sensevoice-int8',
          mode: 'fast',
          status: 'completed',
          progress: 100,
          decoded: false,
          hasRealTimestamps: false,
          createdAt: '',
          updatedAt: '',
          result: {
            taskId: 't-mixed',
            filePath: '/tmp/mixed.wav',
            rawText: '第一句。第二句无时间。第三句。',
            selectedText: '第一句。第二句无时间。第三句。',
            mode: 'fast',
            segments: [
              { segmentId: 1, revision: 1, startSample: 0, endSample: 16000, startMs: 0, endMs: 1000, text: '第一句。' },
              { segmentId: 2, revision: 1, startSample: 0, endSample: 0, text: '第二句无时间。' },
              { segmentId: 3, revision: 1, startSample: 32000, endSample: 48000, startMs: -500, endMs: 3000, text: '第三句。' }
            ],
            warnings: []
          }
        }
      ]
    }
    const batchBridge: BatchBridge = {
      enqueueFiles: vi.fn().mockResolvedValue(queueState),
      getQueue: vi.fn().mockResolvedValue(queueState),
      cancelItem: vi.fn().mockResolvedValue(undefined),
      cancelAll: vi.fn().mockResolvedValue(undefined),
      retryItem: vi.fn().mockResolvedValue(undefined),
      removeItem: vi.fn().mockResolvedValue(undefined),
      clearCompleted: vi.fn().mockResolvedValue(queueState),
      formatItemSubtitle: vi.fn(),
      exportItemSubtitle: vi.fn(),
      exportBatchSubtitles: vi.fn().mockResolvedValue([]),
      pickMediaFiles: vi.fn().mockResolvedValue([]),
      pickSubtitleSavePath: vi.fn().mockResolvedValue(''),
      pickExportDirectory: vi.fn().mockResolvedValue(''),
      onBatchUpdated: vi.fn().mockReturnValue(() => {})
    }
    setBatchBridge(batchBridge)

    const wrapper = mount(AsrPage, {
      global: { plugins: [createTestRouter(), createTestI18n(locale)] }
    })
    await wrapper.find('[data-testid="tab-batch"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="batch-item-batch-mixed"] button').trigger('click')
    await flushPromises()

    // 仅根据后端权威标记禁用 SRT/VTT，TXT 仍可用
    expect((wrapper.find('[data-testid="btn-export-srt"]').element as HTMLButtonElement).disabled).toBe(true)
    expect((wrapper.find('[data-testid="btn-export-vtt"]').element as HTMLButtonElement).disabled).toBe(true)
    expect((wrapper.find('[data-testid="btn-export-raw"]').element as HTMLButtonElement).disabled).toBe(false)

    // 提示与状态徽标涵盖缺失或不完整
    const hint = wrapper.find('[data-testid="no-timestamps-hint"]')
    expect(hint.exists()).toBe(true)
    expect(hint.text()).toBe(expectedHint)
    expect(wrapper.text()).toContain(expectedBadge)

    // 仍能看到全部文字，且不会在无效轴上显示错误时间（例如 00:00 或 -1:59）
    const rawSection = wrapper.find(`section[aria-label="${rawSectionLabel}"]`)
    expect(rawSection.text()).toContain('第一句。')
    expect(rawSection.text()).toContain('第二句无时间。')
    expect(rawSection.text()).toContain('第三句。')
    expect(rawSection.text()).not.toContain('00:00')
    expect(rawSection.text()).not.toContain('-1:')
  })

  it('TtsPage 划词朗读支持密码框拦截提示与剪贴板恢复状态展示', async () => {
    const synthBridge: SynthesisBridge = {
      listVoices: vi.fn().mockResolvedValue({
        installed: true,
        models: [
          {
            id: 'kokoro-int8-multi-lang-v1_1',
            version: '1.1',
            state: 'loaded',
            sampleRate: 24000,
            minSpeed: 0.5,
            maxSpeed: 2.0,
            defaultSpeed: 1.0,
            voiceCount: 1,
            languages: ['zh']
          }
        ],
        voices: [
          {
            id: 'zf_001',
            modelId: 'kokoro-int8-multi-lang-v1_1',
            name: 'zf_001',
            language: 'zh',
            gender: 'female',
            sampleRate: 24000
          }
        ]
      }),
      listOutputDevices: vi.fn().mockResolvedValue([]),
      selectOutputDevice: vi.fn().mockResolvedValue(undefined),
      synthesizeAndPlay: vi.fn(),
      cancelSynthesis: vi.fn(),
      stopPlayback: vi.fn(),
      exportWAV: vi.fn(),
      pickExportWavPath: vi.fn(),
      onProgress: vi.fn().mockReturnValue(() => {})
    }
    setSynthesisBridge(synthBridge)

    let selStateHandler: ((snap: SelectionTTSSnapshot) => void) | null = null
    const selBridge: SelectionTTSBridge = {
      getState: vi.fn().mockResolvedValue({ state: 'idle', charCount: 0, clipboardRestored: false, updatedAt: '' }),
      speakSelection: vi.fn(),
      stopSpeaking: vi.fn().mockResolvedValue(undefined),
      onStateChanged: vi.fn((handler: (snap: SelectionTTSSnapshot) => void) => {
        selStateHandler = handler
        return () => {}
      })
    }
    setSelectionTTSBridge(selBridge)

    const wrapper = mount(TtsPage, {
      global: { plugins: [createTestRouter(), createTestI18n()] }
    })
    await flushPromises()

    // D12 第二轮 2：真实点击页内按钮必然落在自身窗口被拒——页面不再提供该按钮，
    // 改为明确托盘操作说明；停止与状态反馈仍保留。
    const guidance = wrapper.find('[data-testid="selection-tts-tray-guidance"]')
    expect(guidance.exists()).toBe(true)
    expect(guidance.text()).toContain('托盘菜单')
    expect(guidance.text()).toContain('朗读选中文本')
    expect(guidance.text()).not.toContain('剪贴板恢复')
    expect(wrapper.find('[data-testid="btn-speak-selection"]').exists()).toBe(false)
    expect(selBridge.speakSelection).not.toHaveBeenCalled()

    selStateHandler?.(selSnap({state:'capturing',updatedAt:'2026-12-13T00:00:00.500Z'}))
    await flushPromises()
    expect(wrapper.get('[data-testid="btn-stop-selection"]').text()).toContain('停止')
    // 1. 托盘触发被密码框拦截：状态事件驱动错误展示。
    selStateHandler?.(
      selSnap({
        state: 'blocked',
        error: { code: 'SECURE_FIELD_BLOCKED', message: '检测到密码框，已禁止划词朗读', retryable: false },
        updatedAt: '2026-12-13T00:00:01.000Z'
      })
    )
    await flushPromises()
    expect(wrapper.find('[data-testid="selection-tts-error"]').text()).toContain('SECURE_FIELD_BLOCKED')

    // 2. 托盘成功朗读（non-clipboard）：状态展示预览与来源，错误被清除；停止按钮仍可用。
    selStateHandler?.(
      selSnap({
        state: 'speaking',
        taskId: 'tts-1',
        targetApp: 'VS Code',
        charCount: 8,
        previewText: '划词朗读测试文本',
        updatedAt: '2026-12-13T00:00:02.000Z'
      })
    )
    await flushPromises()
    expect(wrapper.find('[data-testid="selection-tts-error"]').exists()).toBe(false)
    const statusText = wrapper.find('[data-testid="selection-tts-status"]').text()
    expect(statusText).toContain('划词朗读测试文本')
    expect(statusText).not.toContain('原剪贴板已安全恢复')

    await wrapper.find('[data-testid="btn-stop-selection"]').trigger('click')
    await flushPromises()
    expect(selBridge.stopSpeaking).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="selection-tts-status"]').text()).toContain('已停止')
  })

  it('selectionTts store 迟到终态与旧停止不得覆盖或误停新任务', async () => {
    let stateHandler: ((snap: SelectionTTSSnapshot) => void) | null = null
    const selBridge: SelectionTTSBridge = {
      getState: vi.fn().mockResolvedValue({ state: 'idle', charCount: 0, clipboardRestored: false, updatedAt: '' }),
      speakSelection: vi.fn(),
      stopSpeaking: vi.fn(async () => {
        // 真实后端顺序：旧任务 stopped 事件先行，新任务 speaking 随后到达；
        // 旧停止请求返回后不得把新任务标为 stopped。
        stateHandler?.({
          state: 'stopped',
          taskId: 'tts-1',
          charCount: 4,
          clipboardRestored: false,
          updatedAt: ''
        })
        stateHandler?.({
          state: 'speaking',
          taskId: 'tts-2',
          charCount: 4,
          previewText: '新任务',
          clipboardRestored: false,
          updatedAt: ''
        })
      }),
      onStateChanged: vi.fn((handler: (snap: SelectionTTSSnapshot) => void) => {
        stateHandler = handler
        return () => {}
      })
    }
    setSelectionTTSBridge(selBridge)

    const store = useSelectionTtsStore()
    store.subscribeEvents()
    stateHandler?.({
      state: 'speaking',
      taskId: 'tts-1',
      charCount: 4,
      previewText: '旧任务',
      clipboardRestored: false,
      updatedAt: ''
    })
    expect(store.snapshot.taskId).toBe('tts-1')

    await store.stopSpeaking()
    expect(store.snapshot.taskId).toBe('tts-2')
    expect(store.snapshot.state).toBe('speaking')

    // 迟到的旧任务终态不得覆盖当前任务。
    stateHandler?.({ state: 'idle', taskId: 'tts-1', charCount: 4, clipboardRestored: false, updatedAt: '' })
    expect(store.snapshot.state).toBe('speaking')
    expect(store.snapshot.taskId).toBe('tts-2')

    // 对当前任务的停止仍正常生效。
    selBridge.stopSpeaking = vi.fn(async () => {})
    await store.stopSpeaking()
    expect(store.snapshot.state).toBe('stopped')
    expect(store.snapshot.taskId).toBe('tts-2')
    store.disposeSubscription()
  })

  it('selectionTts store 迟到 speaking 响应/刷新不得复活已终态任务，托盘成功清除 lastError', async () => {
    let stateHandler: ((snap: SelectionTTSSnapshot) => void) | null = null
    const speakDef = deferred<SelectionTTSSnapshot>()
    const refreshDef = deferred<SelectionTTSSnapshot>()
    const selBridge: SelectionTTSBridge = {
      getState: vi.fn(() => refreshDef.promise),
      speakSelection: vi.fn(() => speakDef.promise),
      stopSpeaking: vi.fn(async () => {}),
      onStateChanged: vi.fn((handler) => {
        stateHandler = handler as typeof stateHandler
        return () => {}
      })
    }
    setSelectionTTSBridge(selBridge)

    const store = useSelectionTtsStore()
    store.subscribeEvents()

    const t1 = '2026-12-13T00:00:01.000Z'
    const t2 = '2026-12-13T00:00:02.000Z'
    const t3 = '2026-12-13T00:00:03.000Z'

    // 先收到密码框拦截错误（托盘失败可见），随后托盘成功事件应清掉 lastError。
    stateHandler?.(
      selSnap({
        state: 'blocked',
        taskId: 'tts-0',
        error: { code: 'SECURE_FIELD_BLOCKED', message: '检测到密码框', retryable: false },
        updatedAt: t1
      })
    )
    expect(store.lastError?.code).toBe('SECURE_FIELD_BLOCKED')

    // 发起朗读（响应 deferred 挂起），期间事件先行：speaking → 自然结束 idle。
    const speakPromise = store.speakSelection({})
    stateHandler?.(
      selSnap({ state: 'speaking', taskId: 'tts-1', previewText: '新选区', updatedAt: t2 })
    )
    expect(store.lastError).toBeNull()
    stateHandler?.(selSnap({ state: 'idle', taskId: 'tts-1', updatedAt: t3 }))
    expect(store.snapshot.state).toBe('idle')

    // 迟到的 speaking 响应（更早时间戳）不得复活该任务。
    speakDef.resolve(selSnap({ state: 'speaking', taskId: 'tts-1', previewText: '新选区', updatedAt: t2 }))
    await speakPromise
    expect(store.snapshot.state).toBe('idle')
    expect(store.snapshot.taskId).toBe('tts-1')

    // 迟到的异步刷新（新任务已 speaking 时返回旧任务更早的 speaking）不得复活旧状态。
    const refreshPromise = store.refreshState()
    stateHandler?.(
      selSnap({ state: 'speaking', taskId: 'tts-2', previewText: '更新的任务', updatedAt: '2026-12-13T00:00:04.000Z' })
    )
    expect(store.snapshot.taskId).toBe('tts-2')
    refreshDef.resolve(selSnap({ state: 'speaking', taskId: 'tts-1', previewText: '新选区', updatedAt: t2 }))
    await refreshPromise
    expect(store.snapshot.taskId).toBe('tts-2')
    expect(store.snapshot.updatedAt).toBe('2026-12-13T00:00:04.000Z')

    // error 终态同样不得被同 task 的迟到 speaking 响应覆盖。
    const speakDef2 = deferred<SelectionTTSSnapshot>()
    selBridge.speakSelection = vi.fn(() => speakDef2.promise)
    const speakPromise2 = store.speakSelection({})
    stateHandler?.(
      selSnap({
        state: 'error',
        taskId: 'tts-2',
        error: { code: 'INTERNAL', message: '播放失败', retryable: false },
        updatedAt: '2026-12-13T00:00:05.000Z'
      })
    )
    speakDef2.resolve(
      selSnap({ state: 'speaking', taskId: 'tts-2', updatedAt: '2026-12-13T00:00:04.500Z' })
    )
    await speakPromise2
    expect(store.snapshot.state).toBe('error')
    expect(store.lastError?.message).toBe('播放失败')
    store.disposeSubscription()
  })

  it('TtsPage 英文 locale 显示托盘操作说明且无页内朗读按钮', async () => {
    const synthBridge: SynthesisBridge = {
      listVoices: vi.fn().mockResolvedValue({
        installed: true,
        models: [{ id: 'kokoro-int8-multi-lang-v1_1', version: '1.1', state: 'loaded', sampleRate: 24000, minSpeed: 0.5, maxSpeed: 2.0, defaultSpeed: 1.0, voiceCount: 1, languages: ['zh'] }],
        voices: [{ id: 'zf_001', modelId: 'kokoro-int8-multi-lang-v1_1', name: 'zf_001', language: 'zh', gender: 'female', sampleRate: 24000 }]
      }),
      listOutputDevices: vi.fn().mockResolvedValue([]),
      selectOutputDevice: vi.fn().mockResolvedValue(undefined),
      synthesizeAndPlay: vi.fn(),
      cancelSynthesis: vi.fn(),
      stopPlayback: vi.fn(),
      exportWAV: vi.fn(),
      pickExportWavPath: vi.fn(),
      onProgress: vi.fn().mockReturnValue(() => {})
    }
    setSynthesisBridge(synthBridge)
    setSelectionTTSBridge({
      getState: vi.fn().mockResolvedValue(selSnap()),
      speakSelection: vi.fn(),
      stopSpeaking: vi.fn().mockResolvedValue(undefined),
      onStateChanged: vi.fn().mockReturnValue(() => {})
    })

    const wrapper = mount(TtsPage, {
      global: { plugins: [createTestRouter(), createTestI18n('en')] }
    })
    await flushPromises()
    const guidance = wrapper.find('[data-testid="selection-tts-tray-guidance"]')
    expect(guidance.exists()).toBe(true)
    expect(guidance.text()).toContain('tray')
    expect(guidance.text()).toContain('Read selected text')
    expect(wrapper.find('[data-testid="btn-speak-selection"]').exists()).toBe(false)
    // 主 TTS 合成按钮保持不变。
    expect(wrapper.find('[data-testid="tts-synthesize-btn"]').exists()).toBe(true)
  })

  it('DictationPage 应用 Profile 支持安全回退提示、增删改启停', async () => {
    const dictBridge: DictationBridge = {
      getState: vi.fn().mockResolvedValue({
        sessionId: '',
        generation: 0,
        state: 'idle',
        textMode: 'fast',
        target: { pid: 0, bundleId: '', appName: '', isEditable: false, isSecureField: false, verified: false },
        deliveryResult: { status: '', clipboardRestored: false, retainedForCopy: false },
        level: 0,
        durationMs: 0,
        updatedAt: ''
      }),
      getConfig: vi.fn().mockResolvedValue({
        hotkey: { pttHotkey: 'RightOption', toggleHotkey: 'Option+Space', pttEnabled: true, toggleEnabled: true },
        textMode: 'fast',
        showHud: true,
        conflicts: [],
        permissions: { microphone: 'granted', accessibility: 'granted', inputMonitoring: 'granted' },
        state: {
          sessionId: '',
          generation: 0,
          state: 'idle',
          textMode: 'fast',
          target: { pid: 0, bundleId: '', appName: '', isEditable: false, isSecureField: false, verified: false },
          deliveryResult: { status: '', clipboardRestored: false, retainedForCopy: false },
          level: 0,
          durationMs: 0,
          updatedAt: ''
        }
      }),
      checkHotkeyConflicts: vi.fn().mockResolvedValue([]),
      updateHotkey: vi.fn(),
      updateMode: vi.fn(),
      startManual: vi.fn(),
      stopManual: vi.fn(),
      cancel: vi.fn(),
      copyLastResult: vi.fn(),
      previewHud: vi.fn(),
      hideHudPreview: vi.fn(),
      onDictationState: vi.fn().mockReturnValue(() => {})
    }
    setDictationBridge(dictBridge)

    const prefBridge: PreferenceBridge = {
      getPreferences: vi.fn().mockResolvedValue({}),
      savePreferences: vi.fn(),
      listTerms: vi.fn().mockResolvedValue([]),
      upsertTerm: vi.fn(),
      deleteTerm: vi.fn(),
      toggleTerm: vi.fn(),
      getHistoryConfig: vi.fn().mockResolvedValue({ enabled: false, retentionDays: 7, maxEntries: 500 }),
      setHistoryEnabled: vi.fn(),
      searchHistory: vi.fn().mockResolvedValue([]),
      deleteHistoryItem: vi.fn(),
      clearHistory: vi.fn(),
      getPermissionSummary: vi.fn().mockResolvedValue({ microphone: 'granted', accessibility: 'granted', inputMonitoring: 'granted' }),
      openSystemPermissionSettings: vi.fn()
    }
    setPreferenceBridge(prefBridge)

    const rwBridge: RewriteBridge = {
      getCapabilities: vi.fn().mockResolvedValue({
        installedModels: [],
        activeModelId: '',
        llmReady: false,
        defaultMode: 'fast'
      }),
      processText: vi.fn()
    }
    setRewriteBridge(rwBridge)

    const profiles: Array<{ id: string; bundleId: string; appName: string; textMode: 'raw' | 'fast' | 'smart' | 'rewrite'; language: string; vocabTag: string; enabled: boolean }> = []
    const profileBridge: ProfileBridge = {
      listProfiles: vi.fn().mockImplementation(async () => [...profiles]),
      upsertProfile: vi.fn().mockImplementation(async (p) => {
        const saved = { ...p, id: p.id || 'prof-1' }
        profiles.push(saved)
        return saved
      }),
      deleteProfile: vi.fn().mockImplementation(async (id) => {
        const idx = profiles.findIndex((p) => p.id === id)
        if (idx >= 0) profiles.splice(idx, 1)
      }),
      toggleProfile: vi.fn().mockImplementation(async (id, enabled) => {
        const found = profiles.find((p) => p.id === id)!
        found.enabled = enabled
        return { ...found }
      }),
      resolveActiveTarget: vi.fn().mockResolvedValue({
        matched: false,
        textMode: 'fast',
        usesLlm: false,
        fallbackReason: 'no_matching_profile'
      })
    }
    setProfileBridge(profileBridge)

    const wrapper = mount(DictationPage, {
      global: { plugins: [createTestRouter(), createTestI18n()] }
    })
    await flushPromises()

    await wrapper.find('[data-testid="tab-profiles"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="profile-safety-banner"]').text()).toContain('其他应用使用默认设置')
    expect(wrapper.find('[data-testid="profile-safety-banner"]').text()).toContain('开始录音时确定目标和处理方式')
    expect(wrapper.find('[data-testid="profile-empty-state"]').exists()).toBe(true)

    await wrapper.find('[data-testid="profile-appname-input"]').setValue('VS Code')
    await wrapper.find('[data-testid="profile-bundleid-input"]').setValue('com.microsoft.VSCode')
    await wrapper.find('[data-testid="profile-mode-select"]').setValue('smart')
    await wrapper.find('[data-testid="btn-profile-save"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="profile-table"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="profile-row-prof-1"]').text()).toContain('com.microsoft.VSCode')

    await wrapper.find('[data-testid="profile-delete-prof-1"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="profile-empty-state"]').exists()).toBe(true)
  })
})
