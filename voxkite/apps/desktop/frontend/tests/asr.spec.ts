import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { createI18n } from 'vue-i18n'
import { createDesktopI18n } from '@/locales'
import AsrPage from '@/pages/AsrPage.vue'
import { setSpeechBridge, type SpeechBridge } from '@/services/speech'
import { setBatchBridge, type BatchBridge } from '@/services/batch'
import { useRuntimeStore } from '@/stores/runtime'
import { useSpeechStore } from '@/stores/speech'
import { useBatchStore } from '@/stores/batch'
import { usePreferenceStore } from '@/stores/preferences'
import { useModelsStore } from '@/stores/models'
import type { ASRTextEvent, BatchQueueItem, BatchQueueSnapshot, TaskProgressEvent } from '@/types/speech'

function createMockBridge() {
  let partialCb: ((ev: ASRTextEvent) => void) | null = null
  let finalCb: ((ev: ASRTextEvent) => void) | null = null
  let completedCb: ((ev: ASRTextEvent) => void) | null = null
  let taskUpdatedCb: ((ev: TaskProgressEvent) => void) | null = null

  const bridge: SpeechBridge = {
    listInputDevices: vi.fn().mockResolvedValue([
      { id: 'mic-1', name: 'Built-in Mic', isDefault: true },
      { id: 'mic-2', name: 'USB Mic', isDefault: false }
    ]),
    selectInputDevice: vi.fn().mockResolvedValue(undefined),
    getPermissionStatus: vi.fn().mockResolvedValue({ microphone: 'granted' }),
    startMicTest: vi.fn().mockResolvedValue({ taskId: 'mic-test-1', sessionId: 'mic-test-1' }),
    stopMicTest: vi.fn().mockResolvedValue(undefined),
    startRealtime: vi.fn().mockResolvedValue({ taskId: 'rt-1-1', sessionId: 'rt-1-1' }),
    stopRealtime: vi.fn().mockResolvedValue({
      sessionId: 'rt-1-1',
      generation: 1,
      kind: 'completed',
      revision: 0,
      segmentId: 0,
      text: '你好 Voxkite。',
      rawText: '你好 voxkite',
      selectedText: '你好 Voxkite。',
      mode: 'fast'
    }),
    cancelRealtime: vi.fn().mockResolvedValue(undefined),
    transcribeFile: vi.fn().mockResolvedValue({ taskId: 'file-1' }),
    cancelFileTask: vi.fn().mockResolvedValue(undefined),
    getFileTaskResult: vi.fn(),
    exportText: vi.fn().mockResolvedValue(undefined),
    pickAudioFile: vi.fn().mockResolvedValue('/tmp/sample.wav'),
    pickExportTxtPath: vi.fn().mockResolvedValue('/tmp/out.txt'),
    onAudioLevel: vi.fn().mockReturnValue(() => {}),
    onASRPartial: vi.fn((cb) => {
      partialCb = cb
      return () => {}
    }),
    onASRFinal: vi.fn((cb) => {
      finalCb = cb
      return () => {}
    }),
    onASRCompleted: vi.fn((cb) => {
      completedCb = cb
      return () => {}
    }),
    onTaskUpdated: vi.fn((cb) => {
      taskUpdatedCb = cb
      return () => {}
    }),
    onTaskFailed: vi.fn().mockReturnValue(() => {})
  }

  return {
    bridge,
    emitPartial: (ev: ASRTextEvent) => partialCb?.(ev),
    emitFinal: (ev: ASRTextEvent) => finalCb?.(ev),
    emitCompleted: (ev: ASRTextEvent) => completedCb?.(ev),
    emitTaskUpdated: (ev: TaskProgressEvent) => taskUpdatedCb?.(ev)
  }
}

async function mountAsrPage(locale = 'zh-CN') {
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/asr', component: AsrPage },
      { path: '/settings', component: { template: '<div />' } },
      { path: '/models', component: { template: '<div />' } }
    ]
  })
  await router.push('/asr')
  await router.isReady()

  const i18n = createDesktopI18n(locale === 'en' ? 'en' : 'zh-CN')

  const runtimeStore = useRuntimeStore()
  runtimeStore.snapshot.capabilities.asr = { task: 'asr', status: 'available', modelId: 'sensevoice-int8' }

  const wrapper = mount(RouterView, {
    global: {
      plugins: [pinia, router, i18n]
    }
  })
  await new Promise((r) => setTimeout(r, 10))
  return { wrapper, speechStore: useSpeechStore(), runtimeStore, prefStore: usePreferenceStore(), modelsStore: useModelsStore(), router }
}

describe('AsrPage UI02 / UI02b', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('uses the application microphone after cold start, change and reset, not the first enumerated default', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore, prefStore } = await mountAsrPage()
    prefStore.preferences.audio.inputDeviceId = 'mic-2'
    await speechStore.loadDevices()
    expect(speechStore.selectedDeviceId).toBe('mic-2')
    await wrapper.get('[data-testid="btn-start-realtime"]').trigger('click')
    await flushPromises()
    expect(mock.bridge.startRealtime).toHaveBeenCalledWith(expect.objectContaining({ deviceId: 'mic-2' }))
    await speechStore.stopRealtime()
    await speechStore.selectDevice('mic-1')
    expect(speechStore.selectedDeviceId).toBe('mic-1')
    await prefStore.applyDeviceSelections('mic-2', '')
    expect(speechStore.selectedDeviceId).toBe('mic-2')
    await prefStore.applyDeviceSelections('', '')
    await speechStore.loadDevices()
    expect(speechStore.selectedDeviceId).toBe('')
    await speechStore.startRealtime()
    expect(mock.bridge.startRealtime).toHaveBeenLastCalledWith(expect.objectContaining({ deviceId: '' }))
    await speechStore.cancelRealtime()
    wrapper.unmount()
  })

  it('keeps controls on foreign failures, ignores foreign levels and handles failure before start returns', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore } = await mountAsrPage()
    const fail = vi.mocked(mock.bridge.onTaskFailed).mock.calls[0][0]
    const level = vi.mocked(mock.bridge.onAudioLevel).mock.calls[0][0]
    const event = { taskId: 'retired', kind: 'asr.realtime', stage: 'failed', progress: 0, terminal: true, message: 'disconnected' }
    await speechStore.startRealtime()
    fail(event)
    level({ sessionId: 'retired', rms: 0.99, peak: 1, bars: [], db: -1, overflowCount: 0, droppedBytes: 0 })
    await flushPromises()
    expect(speechStore.lastError).toBeNull()
    expect(speechStore.level.rms).not.toBe(0.99)
    expect(wrapper.find('[data-testid="btn-stop-realtime"]').exists()).toBe(true)
    await speechStore.stopRealtime()
    fail({ ...event, taskId: 'rt-1-1' })
    expect(speechStore.realtimeState).toBe('completed')
    vi.mocked(mock.bridge.startRealtime).mockImplementationOnce(async () => {
      fail({ ...event, taskId: 'rt-2-2' })
      fail(event)
      return { taskId: 'rt-2-2', sessionId: 'rt-2-2' }
    })
    await speechStore.startRealtime()
    expect(speechStore.realtimeState).toBe('error')
    expect(speechStore.lastError?.message).toBe('disconnected')
    wrapper.unmount()
  })

  it('defaults to fast mode and handles realtime recording with generation guard', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore } = await mountAsrPage()

    expect(speechStore.mode).toBe('fast')
    expect(speechStore.devices.length).toBe(2)

    await wrapper.get('[data-testid="btn-start-realtime"]').trigger('click')
    await new Promise((r) => setTimeout(r, 10))
    expect(mock.bridge.startRealtime).toHaveBeenCalledWith(
      expect.objectContaining({ mode: 'fast' })
    )
    expect(speechStore.realtimeState).toBe('recording')

    // 推送 partial 预览与迟到旧 session 事件（应被丢弃）
    mock.emitPartial({
      sessionId: 'rt-old',
      generation: 0,
      kind: 'partial',
      revision: 1,
      segmentId: 1,
      text: '迟到回调'
    })
    expect(speechStore.partialSegment).toBeNull()

    mock.emitPartial({
      sessionId: 'rt-1-1',
      generation: 1,
      kind: 'partial',
      revision: 1,
      segmentId: 1,
      text: '正在识别...'
    })
    expect(speechStore.partialSegment?.text).toBe('正在识别...')

    await wrapper.get('[data-testid="btn-stop-realtime"]').trigger('click')
    await new Promise((r) => setTimeout(r, 10))
    expect(speechStore.realtimeState).toBe('completed')
    expect(speechStore.selectedText).toBe('你好 Voxkite。')
    expect(speechStore.rawText).toBe('你好 voxkite')
  })

  it('does not hide an active recording when the file tab is selected', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore } = await mountAsrPage()
    await speechStore.startRealtime()
    await wrapper.get('[data-testid="tab-batch"]').trigger('click')
    await flushPromises()
    expect(speechStore.activeTab).toBe('batch')
    expect(wrapper.find('[data-testid="btn-batch-add"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="realtime-strip"] [data-testid="btn-stop-realtime"]').exists()).toBe(true)
    await wrapper.get('[data-testid="tab-settings"]').trigger('click')
    expect(wrapper.get('[data-testid="realtime-model"]').attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="mode-smart"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="btn-batch-add"]').exists()).toBe(false)
    expect(mock.bridge.stopRealtime).not.toHaveBeenCalled()
    await wrapper.get('[data-testid="btn-stop-realtime"]').trigger('click')
    await flushPromises()
    expect(mock.bridge.stopRealtime).toHaveBeenCalledTimes(1)
    expect(speechStore.realtimeState).toBe('completed')
    expect(wrapper.text()).toContain('你好 Voxkite。')
    wrapper.unmount()
  })

  it('keeps the ASR route and its stop control visible until recording ends', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, router, speechStore } = await mountAsrPage()
    await speechStore.startRealtime()
    await router.push('/models')
    expect(router.currentRoute.value.path).toBe('/asr')
    expect(wrapper.get('[data-testid="btn-stop-realtime"]').exists()).toBe(true)
    await speechStore.stopRealtime()
    await router.push('/models')
    expect(router.currentRoute.value.path).toBe('/models')
    wrapper.unmount()
  })

  it('settles an in-flight microphone test and closes it before switching tabs', async () => {
    const mock = createMockBridge()
    let resolveStart!: () => void
    vi.mocked(mock.bridge.startMicTest).mockImplementationOnce(() => new Promise<void>((resolve) => { resolveStart = resolve }))
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore } = await mountAsrPage()
    await wrapper.get('[data-testid="tab-settings"]').trigger('click')
    const start = speechStore.toggleMicTest()
    await wrapper.get('[data-testid="tab-batch"]').trigger('click')
    expect(wrapper.get('[data-testid="tab-settings"]').attributes('aria-selected')).toBe('true')
    resolveStart()
    await start
    await vi.waitFor(() => expect(speechStore.activeTab).toBe('batch'))
    expect(mock.bridge.stopMicTest).toHaveBeenCalledTimes(1)
    expect(speechStore.micTesting).toBe(false)
    wrapper.unmount()
  })

  it('shows realtime options only in Settings and stops a mic test before returning', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore } = await mountAsrPage('en')
    expect(wrapper.find('[data-testid="realtime-model"]').exists()).toBe(false)
    await wrapper.get('[data-testid="tab-settings"]').trigger('click')
    expect(wrapper.text()).toContain('Transcription settings')
    expect(wrapper.text()).toContain('File')
    expect(wrapper.find('[data-testid="btn-start-realtime"]').exists()).toBe(false)
    await wrapper.get('[data-testid="test-microphone"]').trigger('click')
    await flushPromises()
    expect(speechStore.micTesting).toBe(true)
    vi.mocked(mock.bridge.stopMicTest).mockRejectedValueOnce(new Error('busy'))
    await wrapper.get('[data-testid="tab-realtime"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="tab-settings"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.get('[data-testid="asr-navigation-notice"]').text()).toContain('test')
    await wrapper.get('[data-testid="tab-realtime"]').trigger('click')
    await flushPromises()
    expect(speechStore.micTesting).toBe(false)
    expect(wrapper.get('[data-testid="btn-start-realtime"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('switches to unified file & batch transcription tab', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore } = await mountAsrPage()

    expect(wrapper.find('[data-testid="tab-file"]').exists()).toBe(false)
    await wrapper.get('[data-testid="tab-batch"]').trigger('click')
    await vi.waitFor(() => expect(speechStore.activeTab).toBe('batch'))
    expect(wrapper.find('[data-testid="btn-batch-add"]').exists()).toBe(true)
  })
})

// --- D03 回修（审查 14 / 体验 A6·C）：文件区独立设置、拖放、编辑副本、复制/导出变体 ---

function batchItem(partial: Partial<BatchQueueItem> & { id: string }): BatchQueueItem {
  return {
    filePath: `/tmp/${partial.id}.wav`,
    fileName: `${partial.id}.wav`,
    fileSize: 1024,
    model: 'sensevoice-int8',
    language: '',
    mode: 'fast',
    status: 'completed',
    progress: 100,
    decoded: false,
    hasRealTimestamps: true,
    createdAt: '',
    updatedAt: '',
    ...partial
  }
}

function queueSnap(items: BatchQueueItem[]): BatchQueueSnapshot {
  return {
    running: items.some((i) => i.status === 'pending' || i.status === 'decoding' || i.status === 'transcribing'),
    maxConcurrency: 1,
    totalCount: items.length,
    pendingCount: items.filter((i) => i.status === 'pending').length,
    activeCount: items.filter((i) => i.status === 'decoding' || i.status === 'transcribing').length,
    completedCount: items.filter((i) => i.status === 'completed').length,
    failedCount: items.filter((i) => i.status === 'failed').length,
    canceledCount: items.filter((i) => i.status === 'canceled').length,
    items,
    updatedAt: ''
  }
}

function createMockBatchBridge(initial: BatchQueueSnapshot) {
  let state = initial
  let updatedCb: ((snap: BatchQueueSnapshot) => void) | null = null
  let droppedCb: ((paths: string[]) => void) | null = null
  const bridge: BatchBridge = {
    enqueueFiles: vi.fn(async (req: { filePaths: string[]; model?: string; language?: string; mode?: string }) => {
      const items = req.filePaths.map((p, idx) =>
        batchItem({
          id: `drop-${state.items.length + idx + 1}`,
          filePath: p,
          fileName: p.split('/').pop() ?? p,
          model: req.model ?? '',
          language: req.language ?? '',
          mode: (req.mode ?? 'fast') as BatchQueueItem['mode'],
          status: 'pending',
          progress: 0,
          hasRealTimestamps: false
        })
      )
      state = queueSnap([...state.items, ...items])
      return state
    }),
    getQueue: vi.fn(async () => state),
    cancelItem: vi.fn().mockResolvedValue(undefined),
    cancelAll: vi.fn().mockResolvedValue(undefined),
    retryItem: vi.fn().mockResolvedValue(undefined),
    removeItem: vi.fn().mockResolvedValue(undefined),
    clearCompleted: vi.fn(async () => {
      state = queueSnap(state.items.filter((i) => i.status === 'pending' || i.status === 'decoding' || i.status === 'transcribing'))
      return state
    }),
    formatItemSubtitle: vi.fn(),
    exportItemSubtitle: vi.fn().mockResolvedValue({ outputPath: '/tmp/out.srt', format: 'srt', bytesWritten: 10, hasRealTimestamps: true }),
    exportBatchSubtitles: vi.fn().mockResolvedValue([]),
    pickMediaFiles: vi.fn().mockResolvedValue(['/tmp/zh.wav']),
    pickSubtitleSavePath: vi.fn().mockResolvedValue('/tmp/out.srt'),
    pickExportDirectory: vi.fn().mockResolvedValue('/tmp'),
    onBatchUpdated: vi.fn((cb: (snap: BatchQueueSnapshot) => void) => {
      updatedCb = cb
      return () => {
        updatedCb = null
      }
    }),
    onFilesDropped: vi.fn((cb: (paths: string[]) => void) => {
      droppedCb = cb
      return () => {
        droppedCb = null
      }
    })
  }
  return {
    bridge,
    emitQueue: (snap: BatchQueueSnapshot) => {
      state = snap
      updatedCb?.(snap)
    },
    emitDrop: (paths: string[]) => droppedCb?.(paths),
    setState: (snap: BatchQueueSnapshot) => {
      state = snap
    }
  }
}

async function mountBatchPage(locale = 'zh-CN') {
  const mock = createMockBridge()
  setSpeechBridge(mock.bridge)
  const completedItem = batchItem({
    id: 'batch-1',
    fileName: 'meeting.wav',
    model: 'sensevoice-int8',
    language: 'zh',
    mode: 'smart',
    hasRealTimestamps: true,
    result: {
      taskId: 't1',
      filePath: '/tmp/meeting.wav',
      rawText: '你好 voxkite 这是原文',
      selectedText: '你好 Voxkite，这是整理稿。',
      mode: 'smart',
      segments: [{ segmentId: 1, revision: 1, startSample: 0, endSample: 16000, startMs: 0, endMs: 1000, text: '你好 voxkite 这是原文' }],
      warnings: []
    }
  })
  const secondItem = batchItem({
    id: 'batch-2',
    fileName: 'second.wav',
    result: {
      taskId: 't2',
      filePath: '/tmp/second.wav',
      rawText: '第二份原文',
      selectedText: '第二份整理稿',
      mode: 'fast',
      segments: [{ segmentId: 1, revision: 1, startSample: 0, endSample: 16000, startMs: 0, endMs: 1000, text: '第二份原文' }],
      warnings: []
    }
  })
  const batchMock = createMockBatchBridge(queueSnap([completedItem, secondItem]))
  setBatchBridge(batchMock.bridge)

  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/asr', component: AsrPage },
      { path: '/models', component: { template: '<div />' } }
    ]
  })
  await router.push('/asr')
  await router.isReady()
  const i18n = createI18n({ legacy: false, locale, messages: { 'zh-CN': {}, en: {} } })
  const runtimeStore = useRuntimeStore()
  runtimeStore.snapshot.capabilities.asr = { task: 'asr', status: 'available', modelId: 'sensevoice-int8' }
  const host = document.createElement('div')
  document.body.appendChild(host)
  const wrapper = mount(AsrPage, { attachTo: host, global: { plugins: [pinia, router, i18n] } })
  await new Promise((r) => setTimeout(r, 10))
  await wrapper.get('[data-testid="tab-batch"]').trigger('click')
  await new Promise((r) => setTimeout(r, 10))
  return { wrapper, mock, batchMock, batchStore: useBatchStore(), speechStore: useSpeechStore(), completedItem, secondItem }
}

describe('D03 文件转写回修', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: vi.fn().mockResolvedValue(undefined) },
      configurable: true
    })
  })

  it('文件区独立可见设置默认自动+Fast，实时切英文/智能后中文文件仍按冻结设置入队', async () => {
    const { wrapper, speechStore, batchMock, batchStore } = await mountBatchPage()
    speechStore.language = 'en'
    speechStore.mode = 'smart'

    const langSel = wrapper.get('[data-testid="file-language"]')
    expect((langSel.element as HTMLSelectElement).value).toBe('')
    expect(wrapper.get('[data-testid="file-model"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="file-model"]').element as HTMLSelectElement).value).toBe('')
    expect(wrapper.get('[data-testid="file-mode-fast"]').attributes('aria-pressed')).toBe('true')

    await langSel.setValue('zh')
    await wrapper.get('[data-testid="btn-batch-add"]').trigger('click')
    await new Promise((r) => setTimeout(r, 10))

    expect(batchMock.bridge.enqueueFiles).toHaveBeenCalledWith(
      expect.objectContaining({ filePaths: ['/tmp/zh.wav'], language: 'zh', mode: 'fast', model: '' })
    )
    // 入队冻结：入队后改文件语言/实时语言不回写已提交请求
    batchStore.fileLanguage = 'en'
    expect(batchMock.bridge.enqueueFiles).toHaveBeenCalledWith(expect.objectContaining({ language: 'zh' }))
  })

  it('拖放与选文件走同一入口：真实路径、拒绝不支持格式、重复初始化不重复订阅', async () => {
    const { batchMock, batchStore } = await mountBatchPage()
    batchStore.fileLanguage = 'zh'
    batchStore.initFileDrop()
    batchStore.initFileDrop()
    batchMock.emitDrop(['/tmp/dropped.mp3', '/tmp/notes.txt'])
    await new Promise((r) => setTimeout(r, 10))

    expect(batchMock.bridge.enqueueFiles).toHaveBeenCalledTimes(1)
    expect(batchMock.bridge.enqueueFiles).toHaveBeenCalledWith(
      expect.objectContaining({ filePaths: ['/tmp/dropped.mp3'], language: 'zh', mode: 'fast' })
    )
    expect(batchStore.lastError?.message ?? batchStore.notice).toContain('notes.txt')
  })

  it('单文件完成自动聚焦该结果；多文件完成不覆盖手动稳定选中', async () => {
    const single = await mountBatchPage()
    const only = batchItem({ id: 'only-1', status: 'completed', result: { taskId: 'to', filePath: '/tmp/only.wav', rawText: '唯一原文', selectedText: '唯一整理稿', mode: 'fast', segments: [], warnings: [] } })
    single.batchMock.emitQueue(queueSnap([only]))
    expect(single.batchStore.selectedItemId).toBe('only-1')

    const multi = await mountBatchPage()
    multi.batchStore.selectedItemId = 'batch-2'
    const third = batchItem({ id: 'batch-3', status: 'completed', result: { taskId: 't3', filePath: '/tmp/3.wav', rawText: '三', selectedText: '三稿', mode: 'fast', segments: [], warnings: [] } })
    multi.batchMock.emitQueue(queueSnap([multi.completedItem, multi.secondItem, third]))
    expect(multi.batchStore.selectedItemId).toBe('batch-2')
  })

  it('逐项显示时间戳原文、实际模式；正常整理无警告；编辑副本按任务 ID 隔离且不改原文', async () => {
    const { wrapper, batchStore, completedItem } = await mountBatchPage()
    expect(wrapper.text()).toContain('你好 voxkite 这是原文')
    expect(wrapper.text()).toContain('你好 Voxkite，这是整理稿。')
    expect(wrapper.text()).toContain('00:00')
    expect(wrapper.text()).toContain('智能纠错')
    expect(wrapper.find('[data-testid="item-warnings-batch-1"]').exists()).toBe(false)

    for (const view of ['raw', 'selected', 'edited']) {
      await wrapper.get('[data-testid="show-' + view + '"]').trigger('click')
      for (const other of ['raw', 'selected', 'edited']) {
        expect(wrapper.get('[data-testid="btn-copy-' + other + '"]').isVisible()).toBe(other === view)
      }
    }
    const draft = wrapper.get('[data-testid="edit-draft-batch-1"]')
    await draft.setValue('我的编辑稿')
    expect(batchStore.getEditDraft(completedItem)).toBe('我的编辑稿')
    expect(completedItem.result?.selectedText).toBe('你好 Voxkite，这是整理稿。')
    expect(completedItem.result?.rawText).toBe('你好 voxkite 这是原文')

    // 切到另一项再切回，稿件不串、不丢
    await wrapper.get('[data-testid="batch-item-batch-2"] button').trigger('click')
    expect((wrapper.get('[data-testid="edit-draft-batch-2"]').element as HTMLTextAreaElement).value).toBe('第二份整理稿')
    await wrapper.get('[data-testid="batch-item-batch-1"] button').trigger('click')
    expect((wrapper.get('[data-testid="edit-draft-batch-1"]').element as HTMLTextAreaElement).value).toBe('我的编辑稿')

    // 重试不丢未确认编辑稿
    await batchStore.retryItem('batch-1')
    expect(batchStore.getEditDraft(completedItem)).toBe('我的编辑稿')
  })

  it('复制明确变体：成功提示对象；剪贴板拒绝时出现可手选文本', async () => {
    const { wrapper } = await mountBatchPage()
    const writeText = (navigator.clipboard.writeText as ReturnType<typeof vi.fn>)
    await wrapper.get('[data-testid="btn-copy-raw"]').trigger('click')
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining('你好 voxkite 这是原文'))
    expect(wrapper.get('[data-testid="batch-notice-banner"]').text()).toContain('原文')

    writeText.mockRejectedValueOnce(new Error('denied'))
    await wrapper.get('[data-testid="btn-copy-selected"]').trigger('click')
    await new Promise((r) => setTimeout(r, 10))
    const manual = wrapper.get('[data-testid="manual-copy-text"]')
    expect((manual.element as HTMLTextAreaElement).value).toContain('你好 Voxkite，这是整理稿。')
    expect(wrapper.text()).toContain('手动复制')
  })

  it('导出明确变体且取消保存不写文件；字幕仍仅真实时间戳', async () => {
    const { wrapper, mock, batchMock } = await mountBatchPage()
    await wrapper.get('[data-testid="edit-draft-batch-1"]').setValue('编辑后导出内容')
    await wrapper.get('[data-testid="btn-export-edited"]').trigger('click')
    await new Promise((r) => setTimeout(r, 10))
    expect(mock.bridge.pickExportTxtPath).toHaveBeenCalledWith(expect.stringContaining('编辑稿'))
    expect(mock.bridge.exportText).toHaveBeenCalledWith(expect.any(String), '编辑后导出内容')

    vi.mocked(mock.bridge.pickExportTxtPath).mockResolvedValueOnce('')
    await wrapper.get('[data-testid="btn-export-raw"]').trigger('click')
    await new Promise((r) => setTimeout(r, 10))
    expect(mock.bridge.exportText).toHaveBeenCalledTimes(1)
    expect(batchMock.bridge.exportItemSubtitle).not.toHaveBeenCalled()
  })

  it('清除有未确认编辑稿时必须确认（焦点进弹窗、Esc/取消保留），确认后才清除', async () => {
    const { wrapper, batchMock } = await mountBatchPage()
    await wrapper.get('[data-testid="edit-draft-batch-1"]').setValue('未确认稿件')
    await wrapper.get('[data-testid="btn-batch-clear"]').trigger('click')
    await new Promise((r) => setTimeout(r, 10))
    expect(wrapper.find('[data-testid="confirm-clear-dialog"]').exists()).toBe(true)
    expect(batchMock.bridge.clearCompleted).not.toHaveBeenCalled()
    expect(document.activeElement?.getAttribute('data-testid')).toBe('confirm-clear-cancel')

    // Esc 关闭弹窗且保留稿件、不执行清除
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await new Promise((r) => setTimeout(r, 10))
    expect(wrapper.find('[data-testid="confirm-clear-dialog"]').exists()).toBe(false)
    expect(batchMock.bridge.clearCompleted).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="btn-batch-clear"]').trigger('click')
    await wrapper.get('[data-testid="confirm-clear-cancel"]').trigger('click')
    expect(batchMock.bridge.clearCompleted).not.toHaveBeenCalled()
    expect((wrapper.get('[data-testid="edit-draft-batch-1"]').element as HTMLTextAreaElement).value).toBe('未确认稿件')

    await wrapper.get('[data-testid="btn-batch-clear"]').trigger('click')
    await wrapper.get('[data-testid="confirm-clear-ok"]').trigger('click')
    await new Promise((r) => setTimeout(r, 10))
    expect(batchMock.bridge.clearCompleted).toHaveBeenCalledTimes(1)
  })

  it('实时结果复制被拒时显示可手选文本（TranscriptView）', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper } = await mountAsrPage()
    await wrapper.get('[data-testid="btn-start-realtime"]').trigger('click')
    await new Promise((r) => setTimeout(r, 10))
    await wrapper.get('[data-testid="btn-stop-realtime"]').trigger('click')
    await new Promise((r) => setTimeout(r, 10))

    vi.spyOn(navigator.clipboard, 'writeText').mockRejectedValueOnce(new Error('denied'))
    const copyBtn = wrapper.findAll('button').find((b) => b.text().includes('复制文本'))
    expect(copyBtn).toBeTruthy()
    await copyBtn!.trigger('click')
    await new Promise((r) => setTimeout(r, 10))
    const manual = wrapper.get('[data-testid="realtime-manual-copy-text"]')
    expect((manual.element as HTMLTextAreaElement).value).toContain('你好 Voxkite。')
  })

  it('处理分类：原文兜底保留原因不标快速纠错、明确 fast 才回退、正常同文无警告', async () => {
    const { wrapper, batchMock } = await mountBatchPage()
    const mk = (id: string, reqMode: BatchQueueItem['mode'], resMode: string, raw: string, sel: string, warnings: string[]) =>
      batchItem({
        id,
        mode: reqMode,
        result: {
          taskId: `t-${id}`,
          filePath: `/tmp/${id}.wav`,
          rawText: raw,
          selectedText: sel,
          mode: resMode,
          segments: [{ segmentId: 1, revision: 1, startSample: 0, endSample: 16000, startMs: 0, endMs: 1000, text: raw }],
          warnings
        }
      })

    // 原文兜底（post-processing failed）：mode 仍为 smart，整理稿=原文，原因保留
    batchMock.emitQueue(queueSnap([mk('fb-1', 'smart', 'smart', '原文兜底文本', '原文兜底文本', ['post-processing failed: UNSUPPORTED'])]))
    await new Promise((r) => setTimeout(r, 10))
    expect(wrapper.text()).toContain('整理未完成，已保留原文')
    expect(wrapper.text()).toContain('UNSUPPORTED')
    expect(wrapper.text()).not.toContain('已改用快速纠错')
    expect(wrapper.get('[data-testid="item-warnings-fb-1"]').exists()).toBe(true)

    // 原文兜底（rewrite skipped）
    batchMock.emitQueue(queueSnap([mk('fb-2', 'rewrite', 'rewrite', '跳过文本', '跳过文本', ['rewrite skipped: heavy slot unavailable'])]))
    await new Promise((r) => setTimeout(r, 10))
    expect(wrapper.text()).toContain('整理未完成，已保留原文')
    expect(wrapper.text()).toContain('heavy slot unavailable')
    expect(wrapper.text()).not.toContain('已改用快速纠错')

    // 原文兜底（no text processor is configured）
    batchMock.emitQueue(queueSnap([mk('fb-3', 'smart', 'smart', '无处理器文本', '无处理器文本', ['no text processor is configured'])]))
    await new Promise((r) => setTimeout(r, 10))
    expect(wrapper.text()).toContain('整理未完成，已保留原文')
    expect(wrapper.text()).toContain('no text processor is configured')
    expect(wrapper.text()).not.toContain('已改用快速纠错')

    // 明确 fast 回退：实际模式确为 fast 才可标回退
    batchMock.emitQueue(queueSnap([mk('fb-4', 'smart', 'fast', '快速原文', '快速整理稿', [])]))
    await new Promise((r) => setTimeout(r, 10))
    expect(wrapper.text()).toContain('已改用快速纠错')
    expect(wrapper.text()).not.toContain('整理未完成，已保留原文')
    expect(wrapper.find('[data-testid="item-warnings-fb-4"]').exists()).toBe(false)

    // 正常：原文与整理相同且无警告，不标兜底、不显示警告框
    batchMock.emitQueue(queueSnap([mk('fb-5', 'fast', 'fast', '相同文本', '相同文本', [])]))
    await new Promise((r) => setTimeout(r, 10))
    expect(wrapper.text()).not.toContain('整理未完成，已保留原文')
    expect(wrapper.text()).not.toContain('已改用快速纠错')
    expect(wrapper.find('[data-testid="item-warnings-fb-5"]').exists()).toBe(false)
  })

  it('复制迟到 Promise：切换项目/编辑新版本/移除后不串提示与手选文本', async () => {
    const { wrapper, batchStore } = await mountBatchPage()
    let settle: { resolve: () => void; reject: (e: Error) => void } | null = null
    vi.spyOn(navigator.clipboard, 'writeText').mockImplementation(
      () =>
        new Promise<void>((resolve, reject) => {
          settle = { resolve, reject }
        })
    )

    // 切换项目后迟到拒绝：手选文本不得出现在新项目下
    const click1 = wrapper.get('[data-testid="btn-copy-raw"]').trigger('click')
    await wrapper.get('[data-testid="batch-item-batch-2"] button').trigger('click')
    settle!.reject(new Error('denied'))
    await click1
    await new Promise((r) => setTimeout(r, 10))
    expect(wrapper.find('[data-testid="manual-copy-text"]').exists()).toBe(false)
    expect(batchStore.notice).toBe('')

    // 切回后编辑新版本，迟到成功不得提示已复制旧编辑稿
    await wrapper.get('[data-testid="batch-item-batch-1"] button').trigger('click')
    const click2 = wrapper.get('[data-testid="btn-copy-edited"]').trigger('click')
    await wrapper.get('[data-testid="edit-draft-batch-1"]').setValue('改过的新版本')
    settle!.resolve()
    await click2
    await new Promise((r) => setTimeout(r, 10))
    expect(batchStore.notice).toBe('')
    expect(wrapper.get('[data-testid="btn-copy-edited"]').text()).not.toContain('已复制')

    // 移除后迟到拒绝：不得恢复手选/成功提示
    const click3 = wrapper.get('[data-testid="btn-copy-selected"]').trigger('click')
    await wrapper.get('[data-testid="btn-remove-item-batch-1"]').trigger('click')
    settle!.reject(new Error('denied'))
    await click3
    await new Promise((r) => setTimeout(r, 10))
    expect(wrapper.find('[data-testid="manual-copy-text"]').exists()).toBe(false)
    expect(batchStore.notice).toBe('')
  })

  it('exportItem(md/txt) 恢复后端字幕路径与格式；空文本导出不打开选择器', async () => {
    const { batchStore, batchMock, mock, completedItem } = await mountBatchPage()
    await batchStore.exportItem(completedItem, 'md')
    expect(batchMock.bridge.pickSubtitleSavePath).toHaveBeenCalledWith('meeting.md')
    expect(batchMock.bridge.exportItemSubtitle).toHaveBeenCalledWith('batch-1', 'md', '/tmp/out.srt')

    vi.mocked(mock.bridge.pickExportTxtPath).mockClear()
    const empty = batchItem({
      id: 'empty-1',
      result: { taskId: 'te', filePath: '/tmp/e.wav', rawText: '', selectedText: '', mode: 'fast', segments: [], warnings: [] }
    })
    await batchStore.exportItemText(empty, 'raw')
    expect(mock.bridge.pickExportTxtPath).not.toHaveBeenCalled()
    expect(batchStore.lastError?.code).toBe('EMPTY_TEXT')

    // 空队列：emit 空快照后选中清空、空态出现
    const { wrapper, batchMock: bm } = await mountBatchPage()
    bm.emitQueue(queueSnap([]))
    await new Promise((r) => setTimeout(r, 10))
    expect(wrapper.find('[data-testid="batch-empty-state"]').exists()).toBe(true)
  })

  it('实时复制迟到拒绝后结果已变更：不串旧文本手选', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore } = await mountAsrPage()
    await wrapper.get('[data-testid="btn-start-realtime"]').trigger('click')
    await new Promise((r) => setTimeout(r, 10))
    await wrapper.get('[data-testid="btn-stop-realtime"]').trigger('click')
    await new Promise((r) => setTimeout(r, 10))

    let rejectWrite: ((e: Error) => void) | null = null
    vi.spyOn(navigator.clipboard, 'writeText').mockImplementation(
      () =>
        new Promise<void>((_, reject) => {
          rejectWrite = reject
        })
    )
    const copyBtn = wrapper.findAll('button').find((b) => b.text().includes('复制文本'))!
    const pending = copyBtn.trigger('click')
    speechStore.selectedText = '新版本结果'
    speechStore.rawText = '新版本结果'
    await new Promise((r) => setTimeout(r, 10))
    rejectWrite!(new Error('denied'))
    await pending
    await new Promise((r) => setTimeout(r, 10))
    expect(wrapper.find('[data-testid="realtime-manual-copy-text"]').exists()).toBe(false)
  })

  it('英文语言下文件区状态、按钮、空态、导出与警告均切换', async () => {
    const { wrapper, batchMock } = await mountBatchPage('en')
    const text = wrapper.text()
    expect(text).toContain('File language')
    expect(text).toContain('Auto')
    expect(text).toContain('Completed')
    expect(text).toContain('Copy original')
    expect(text).toContain('Export SRT')
    expect(text).toContain('Processed text')
    expect(text).not.toContain('添加音视频')
    expect(text).not.toContain('已完成')
    expect(text).not.toContain('清理已结束')
    expect(text).not.toContain('导出 SRT')
    expect(text).not.toContain('识别详情')

    // 英文空态
    batchMock.emitQueue(queueSnap([]))
    await new Promise((r) => setTimeout(r, 10))
    expect(wrapper.text()).toContain('No batch tasks yet')
    expect(wrapper.text()).not.toContain('暂无批量转写任务')
  })
})

it('浮动字幕独立使用双语原文并保留普通录音配置', async () => {
  const mock = createMockBridge()
  setSpeechBridge(mock.bridge)
  const { wrapper, speechStore } = await mountAsrPage()
  await wrapper.get('[data-testid="start-captions"]').trigger('click')
  await flushPromises()
  expect(mock.bridge.startRealtime).toHaveBeenCalledWith(expect.objectContaining({ captions: true, mode: 'raw', model: 'zipformer-streaming-zh-en' }))
  expect(speechStore.mode).toBe('fast')
  wrapper.unmount()
  mock.emitCompleted({ sessionId: 'rt-1-1', generation: 1, kind: 'completed', rawText: '测试字幕', selectedText: '测试字幕' } as ASRTextEvent)
  expect(speechStore.realtimeState).toBe('completed')
  expect(speechStore.rawText).toBe('测试字幕')
})

// --- D03（2026-12-13 模型选择与字幕）：普通实时已安装离线模型、跟随默认、开始锁定、实际模型；
// --- 悬浮字幕独立实时/分段、四样式参数、折叠面板与就地预览 ---
const CAPTION_STORAGE_KEY = 'voxkite.caption-style.v1'

function setPrefAsrModel(prefStore: ReturnType<typeof usePreferenceStore>, model: string) {
  prefStore.preferences = {
    ...prefStore.preferences,
    audio: { ...prefStore.preferences.audio, asrModel: model } as ReturnType<typeof usePreferenceStore>['preferences']['audio'] & { asrModel: string }
  }
}

function setRuntimeAsrModels(runtimeStore: ReturnType<typeof useRuntimeStore>) {
  runtimeStore.snapshot.models = [
    { id: 'sensevoice-int8', version: '1', provider: 'sherpa', task: 'asr', verification: 'verified', capabilities: ['offline'], state: 'VERIFIED', refCount: 0 },
    { id: 'parakeet-tdt-0.6b-v3-int8', version: '1', provider: 'sherpa', task: 'asr', verification: 'verified', capabilities: ['offline'], state: 'VERIFIED', refCount: 0 },
    { id: 'zipformer-streaming-zh-en', version: '1', provider: 'sherpa', task: 'asr', verification: 'verified', capabilities: ['true_streaming'], state: 'VERIFIED', refCount: 0 }
  ]
}

describe('D03 实时模型选择与悬浮字幕', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
  })

  it('普通实时：已安装离线模型选项跟随 preferences.audio.asrModel，开始锁定且结果显示实际模型', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore, runtimeStore, prefStore } = await mountAsrPage()
    setRuntimeAsrModels(runtimeStore)
    await new Promise((r) => setTimeout(r, 10))

    await wrapper.get('[data-testid="tab-settings"]').trigger('click')
    await flushPromises()
    const modelSelect = wrapper.get('[data-testid="realtime-model"]')
    const optionValues = modelSelect.findAll('option').map((o) => (o.element as HTMLOptionElement).value)
    expect(optionValues).toContain('sensevoice-int8')
    expect(optionValues).toContain('parakeet-tdt-0.6b-v3-int8')
    expect(optionValues).not.toContain('zipformer-streaming-zh-en')

    // 空闲时跟随默认模型变化
    setPrefAsrModel(prefStore, 'parakeet-tdt-0.6b-v3-int8')
    await new Promise((r) => setTimeout(r, 10))
    expect(speechStore.selectedModel).toBe('parakeet-tdt-0.6b-v3-int8')
    expect((wrapper.get('[data-testid="realtime-model"]').element as HTMLSelectElement).value).toBe('parakeet-tdt-0.6b-v3-int8')

    setPrefAsrModel(prefStore, 'sensevoice-int8')
    await new Promise((r) => setTimeout(r, 10))
    expect(speechStore.selectedModel).toBe('sensevoice-int8')

    vi.mocked(mock.bridge.startRealtime).mockResolvedValueOnce({
      taskId: 'rt-lock-1',
      sessionId: 'rt-lock-1',
      model: 'sensevoice-int8'
    } as Awaited<ReturnType<SpeechBridge['startRealtime']>>)
    await wrapper.get('[data-testid="tab-realtime"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="btn-start-realtime"]').trigger('click')
    await flushPromises()

    const request = vi.mocked(mock.bridge.startRealtime).mock.calls.at(-1)?.[0] as unknown as Record<string, unknown>
    expect(request).toEqual(expect.objectContaining({ model: 'sensevoice-int8', mode: 'fast' }))
    expect(request.captions).toBeUndefined()
    expect(request.captionMode).toBeUndefined()
    expect(request.captionStyle).toBeUndefined()

    // 开始后锁定：选择禁用，偏好变化不改本次模型
    expect(speechStore.realtimeState).toBe('recording')
    await wrapper.get('[data-testid="tab-settings"]').trigger('click')
    await flushPromises()
    expect((wrapper.get('[data-testid="realtime-model"]').element as HTMLSelectElement).disabled).toBe(true)
    setPrefAsrModel(prefStore, 'parakeet-tdt-0.6b-v3-int8')
    await new Promise((r) => setTimeout(r, 10))
    expect(speechStore.selectedModel).toBe('sensevoice-int8')

    await wrapper.get('[data-testid="tab-realtime"]').trigger('click')
    await flushPromises()
    // 结果显示实际模型（startRealtime 返回值），不是偏好里的新值
    expect(speechStore.actualModel).toBe('sensevoice-int8')
    expect(wrapper.get('[data-testid="actual-model"]').text()).toContain('sensevoice-int8')
    expect(wrapper.get('[data-testid="actual-model"]').text()).toContain('正在使用')

    await wrapper.get('[data-testid="btn-stop-realtime"]').trigger('click')
    await flushPromises()
    expect(speechStore.realtimeState).toBe('completed')
    expect(wrapper.get('[data-testid="actual-model"]').text()).toContain('sensevoice-int8')
    wrapper.unmount()
  })

  it('目录已加载时只列真实已安装离线模型（installedOnDisk + offline）', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, modelsStore } = await mountAsrPage()
    await flushPromises()
    await wrapper.get('[data-testid="tab-settings"]').trigger('click')
    ;(modelsStore as unknown as { models: unknown[] }).models = [
      { id: 'sensevoice-int8', task: 'asr', capabilities: ['offline'], installedOnDisk: true },
      { id: 'parakeet-tdt-0.6b-v3-int8', task: 'asr', capabilities: ['offline'], installedOnDisk: false },
      { id: 'zipformer-streaming-zh-en', task: 'asr', capabilities: ['true_streaming'], installedOnDisk: true },
      { id: 'kokoro-int8-multi-lang-v1_1', task: 'tts', capabilities: ['offline'], installedOnDisk: true }
    ]
    await new Promise((r) => setTimeout(r, 10))
    const optionValues = wrapper
      .get('[data-testid="realtime-model"]')
      .findAll('option')
      .map((o) => (o.element as HTMLOptionElement).value)
    expect(optionValues).toEqual(['', 'sensevoice-int8'])
    wrapper.unmount()
  })

  it('links from the recording controls to the single caption preference', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { router, wrapper, prefStore, speechStore } = await mountAsrPage()
    prefStore.preferences.audio.captionModel = 'future-live'
    await flushPromises()
    const link = wrapper.get('[data-testid="caption-model-settings"]')
    expect(link.text()).toContain('future-live')
    speechStore.realtimeState = 'recording'
    await flushPromises()
    expect(wrapper.find('[data-testid="caption-model-settings"]').exists()).toBe(false)
    speechStore.realtimeState = 'idle'
    await flushPromises()
    await wrapper.get('[data-testid="caption-model-settings"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/settings?tab=audio&focus=caption-model')
    expect(mock.bridge.startRealtime).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('uses the configured true-streaming variant in the caption hint and keeps it out of offline selectors', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, runtimeStore, prefStore } = await mountAsrPage()
    const online = 'future-realtime-bilingual'
    const offline = 'future-offline-bilingual'
    prefStore.preferences.audio.captionModel = online
    runtimeStore.snapshot.models = [online, offline].map(id => ({
      id, task: 'asr', capabilities: [id === online ? 'true_streaming' : 'offline'],
      state: 'ready', refCount: 0, verification: 'verified', provider: 'sherpa-onnx', version: 'fixture'
    }))
    runtimeStore.snapshot.capabilities.asr.modelId = online
    await wrapper.get('[data-testid="tab-settings"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="caption-mode-hint"]').text()).toContain(online)
    expect(wrapper.get('[data-testid="realtime-model"]').text()).not.toContain(online)
    await wrapper.get('[data-testid="tab-batch"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="file-model"]').text()).not.toContain(online)
    expect(wrapper.get('[data-testid="file-model"]').text()).toContain(offline)
    await wrapper.get('[data-testid="tab-realtime"]').trigger('click')
    await wrapper.get('[data-testid="start-captions"]').trigger('click')
    await flushPromises()
    expect(mock.bridge.startRealtime).toHaveBeenCalledWith(expect.objectContaining({ captions: true, model: online, mode: 'raw' }))
    await wrapper.get('[data-testid="btn-stop-realtime"]').trigger('click')
    await flushPromises()
    wrapper.unmount()
  })

  it('悬浮字幕：实时默认 zipformer，分段用普通所选模型（空自动），均带四样式参数', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore } = await mountAsrPage()
    speechStore.selectedModel = 'sensevoice-int8'
    speechStore.captionStyle = 'frost'
    speechStore.captionFontSize = 28
    speechStore.captionOpacity = 60
    speechStore.captionLines = 3
    speechStore.captionMode = 'streaming'
    await new Promise((r) => setTimeout(r, 10))

    await wrapper.get('[data-testid="start-captions"]').trigger('click')
    await flushPromises()
    expect(mock.bridge.startRealtime).toHaveBeenCalledWith(
      expect.objectContaining({
        captions: true,
        model: 'zipformer-streaming-zh-en',
        language: '',
        mode: 'raw',
        captionMode: 'streaming',
        captionStyle: 'frost',
        captionFontSize: 28,
        captionOpacity: 60,
        captionLines: 3
      })
    )
    // 字幕不改普通录音配置
    expect(speechStore.mode).toBe('fast')
    expect(speechStore.selectedModel).toBe('sensevoice-int8')

    await wrapper.get('[data-testid="btn-stop-realtime"]').trigger('click')
    await flushPromises()
    expect(speechStore.realtimeState).toBe('completed')

    // 分段：普通所选模型，空 = 自动；语言使用普通设置，字幕始终保留原文
    speechStore.captionMode = 'segmented'
    speechStore.selectedModel = ''
    speechStore.language = 'zh'
    await wrapper.get('[data-testid="start-captions"]').trigger('click')
    await flushPromises()
    expect(mock.bridge.startRealtime).toHaveBeenLastCalledWith(
      expect.objectContaining({
        captions: true,
        model: '',
        language: 'zh',
        mode: 'raw',
        captionMode: 'segmented',
        captionStyle: 'frost',
        captionFontSize: 28,
        captionOpacity: 60,
        captionLines: 3
      })
    )
    wrapper.unmount()
  })

  it('字幕样式参数：默认 22/95/2，越界钳制，本地存储仅样式参数且重挂载恢复，坏数据回默认', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const first = await mountAsrPage()
    expect(first.speechStore.captionStyle).toBe('capsule')
    expect(first.speechStore.captionFontSize).toBe(22)
    expect(first.speechStore.captionOpacity).toBe(95)
    expect(first.speechStore.captionLines).toBe(2)
    expect(first.speechStore.captionMode).toBe('streaming')

    first.speechStore.captionFontSize = 100
    first.speechStore.captionOpacity = 10
    first.speechStore.captionLines = 9
    first.speechStore.captionStyle = 'blue'
    await new Promise((r) => setTimeout(r, 10))
    expect(first.speechStore.captionFontSize).toBe(36)
    expect(first.speechStore.captionOpacity).toBe(40)
    expect(first.speechStore.captionLines).toBe(3)

    const raw = localStorage.getItem(CAPTION_STORAGE_KEY)
    expect(raw).toBeTruthy()
    const persisted = JSON.parse(raw as string) as Record<string, unknown>
    expect(Object.keys(persisted).sort()).toEqual(['captionFontSize', 'captionLines', 'captionOpacity', 'captionStyle'])
    expect(persisted).toEqual({ captionStyle: 'blue', captionFontSize: 36, captionOpacity: 40, captionLines: 3 })
    first.wrapper.unmount()

    const second = await mountAsrPage()
    expect(second.speechStore.captionStyle).toBe('blue')
    expect(second.speechStore.captionFontSize).toBe(36)
    expect(second.speechStore.captionOpacity).toBe(40)
    expect(second.speechStore.captionLines).toBe(3)
    second.wrapper.unmount()

    localStorage.setItem(CAPTION_STORAGE_KEY, 'not-json')
    const third = await mountAsrPage()
    expect(third.speechStore.captionFontSize).toBe(22)
    expect(third.speechStore.captionOpacity).toBe(95)
    expect(third.speechStore.captionLines).toBe(2)
    third.wrapper.unmount()
  })

  it('字幕面板：默认折叠、模式提示准确、展开后就地预览随样式/字号/透明度/行数实时变化', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore } = await mountAsrPage()
    await wrapper.get('[data-testid="tab-settings"]').trigger('click')

    // 首屏折叠：样式控件不渲染，但模式切换与当前模式提示可见
    expect(wrapper.get('[data-testid="caption-panel-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.find('[data-testid="caption-font-size"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="caption-mode-hint"]').text()).toContain('zipformer-streaming-zh-en')
    expect(wrapper.get('[data-testid="caption-mode-hint"]').text()).not.toContain('固定')

    await wrapper.get('[data-testid="caption-mode-segmented"]').trigger('click')
    expect(speechStore.captionMode).toBe('segmented')
    expect(wrapper.get('[data-testid="caption-mode-hint"]').text()).toContain('所选')
    expect(wrapper.get('[data-testid="caption-mode-hint"]').text()).toContain('自动')

    await wrapper.get('[data-testid="caption-panel-toggle"]').trigger('click')
    expect(wrapper.get('[data-testid="caption-panel-toggle"]').attributes('aria-expanded')).toBe('true')

    await wrapper.get('[data-testid="caption-style-blue"]').trigger('click')
    expect(speechStore.captionStyle).toBe('blue')

    await wrapper.get('[data-testid="caption-font-size"]').setValue(30)
    expect(speechStore.captionFontSize).toBe(30)

    await wrapper.get('[data-testid="caption-opacity"]').setValue(50)
    expect(speechStore.captionOpacity).toBe(50)

    await wrapper.get('[data-testid="caption-lines-3"]').trigger('click')
    expect(speechStore.captionLines).toBe(3)

    const preview = wrapper.get('[data-testid="caption-preview"]')
    const previewStyle = preview.attributes('style') ?? ''
    expect(previewStyle).toContain('30px')
    expect(previewStyle).toContain('214')
    expect(previewStyle).toContain('0.5')
    expect(preview.text()).toContain('预览')

    // 四个样式按钮齐全
    for (const style of ['capsule', 'ink', 'frost', 'blue']) {
      expect(wrapper.find(`[data-testid="caption-style-${style}"]`).exists()).toBe(true)
    }
    wrapper.unmount()
  })

  it('英文适配：字幕面板与模式提示为英文、无中文提示残留', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore } = await mountAsrPage('en')
    await wrapper.get('[data-testid="tab-settings"]').trigger('click')

    expect(wrapper.get('[data-testid="caption-mode-hint"]').text()).toContain('zipformer-streaming-zh-en')
    expect(wrapper.get('[data-testid="caption-mode-hint"]').text()).not.toContain('Always')
    await wrapper.get('[data-testid="caption-mode-segmented"]').trigger('click')
    expect(wrapper.get('[data-testid="caption-mode-hint"]').text()).toContain('selected above')
    expect(wrapper.get('[data-testid="caption-mode-hint"]').text()).toContain('auto')

    await wrapper.get('[data-testid="caption-panel-toggle"]').trigger('click')
    expect(wrapper.text()).toContain('Brand blue')
    expect(wrapper.text()).toContain('Font size')
    expect(wrapper.text()).toContain('Opacity')
    expect(wrapper.text()).toContain('Max lines')
    expect(wrapper.text()).not.toContain('字幕模式')
    expect(wrapper.text()).not.toContain('固定使用')
    wrapper.unmount()
  })
})
