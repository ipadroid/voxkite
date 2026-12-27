import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import { createI18n } from 'vue-i18n'
import { createDesktopI18n } from '@/locales'
import AsrPage from '@/pages/AsrPage.vue'
import { setSpeechBridge, type SpeechBridge } from '@/services/speech'
import { setBatchBridge, type BatchBridge } from '@/services/batch'
import { setPreferenceBridge, type PreferenceBridge } from '@/services/preferences'
import { createEmptySnapshot, useRuntimeStore } from '@/stores/runtime'
import { useRewriteStore } from '@/stores/rewrite'
import { useSpeechStore } from '@/stores/speech'
import { useBatchStore } from '@/stores/batch'
import { createDefaultPreferences, usePreferenceStore } from '@/stores/preferences'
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

  it('悬浮字幕：实时固定 zipformer，分段用普通所选模型（空自动），均带四样式参数', async () => {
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
    expect(wrapper.get('[data-testid="caption-mode-hint"]').text()).not.toContain('zipformer-streaming-zh-en')
    expect(wrapper.get('[data-testid="caption-mode-hint"]').text()).toContain('默认')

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

    expect(wrapper.get('[data-testid="caption-mode-hint"]').text()).not.toContain('zipformer-streaming-zh-en')
    expect(wrapper.get('[data-testid="caption-mode-hint"]').text()).toContain('Settings')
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

  it('能力 ID 指向流式模型时，实时自动选项与列表均排除仅流式（含新 true_streaming 模型）', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, runtimeStore, modelsStore, prefStore } = await mountAsrPage()
    prefStore.preferences.audio.asrModel = ''
    modelsStore.models = []
    runtimeStore.snapshot.capabilities.asr = {
      task: 'asr',
      status: 'available',
      modelId: 'zipformer-streaming-zh-en'
    }
    runtimeStore.snapshot.models = [
      {
        id: 'zipformer-streaming-zh-en',
        version: '1',
        provider: 'sherpa-onnx',
        task: 'asr',
        verification: 'verified',
        capabilities: ['true_streaming'],
        state: 'READY',
        refCount: 0
      },
      {
        id: 'new-true-streaming-asr',
        version: '1',
        provider: 'sherpa-onnx',
        task: 'asr',
        verification: 'verified',
        capabilities: ['true_streaming'],
        state: 'READY',
        refCount: 0
      },
      {
        id: 'blocked-offline-asr',
        version: '1',
        provider: 'sherpa-onnx',
        task: 'asr',
        verification: 'blocked',
        capabilities: ['offline'],
        state: 'READY',
        refCount: 0
      },
      {
        id: 'sensevoice-int8',
        version: '1',
        provider: 'sherpa-onnx',
        task: 'asr',
        verification: 'verified',
        capabilities: ['offline'],
        state: 'ABSENT',
        refCount: 0
      }
    ]
    await flushPromises()

    await wrapper.get('[data-testid="tab-settings"]').trigger('click')
    const select = wrapper.get('[data-testid="realtime-model"]')
    const optionValues = select.findAll('option').map((o) => o.attributes('value'))
    const autoOptionText = select.find('option[value=""]').text()

    expect(autoOptionText).not.toContain('zipformer-streaming-zh-en')
    expect(autoOptionText).not.toContain('new-true-streaming-asr')
    expect(autoOptionText).toContain('sensevoice-int8')
    expect(optionValues).toEqual(['', 'sensevoice-int8'])

    // 当能力 ID 指向未知 ID 的新 true_streaming 模型时，同样不得出现在自动选项中
    runtimeStore.snapshot.capabilities.asr = {
      task: 'asr',
      status: 'available',
      modelId: 'new-true-streaming-asr'
    }
    await flushPromises()
    expect(select.find('option[value=""]').text()).not.toContain('new-true-streaming-asr')
    expect(select.find('option[value=""]').text()).toContain('sensevoice-int8')

    // 目录加载后保持已装目录优先
    modelsStore.models = [
      {
        id: 'parakeet-tdt-0.6b-v3-int8',
        version: 'v3',
        provider: 'sherpa-onnx',
        task: 'asr',
        verification: 'verified',
        capabilities: ['offline'],
        state: 'ABSENT',
        installedOnDisk: true,
        canLoad: true,
        canDelete: true
      } as never,
      {
        id: 'new-true-streaming-asr',
        version: '1',
        provider: 'sherpa-onnx',
        task: 'asr',
        verification: 'verified',
        capabilities: ['true_streaming'],
        state: 'READY',
        installedOnDisk: true,
        canLoad: false,
        canDelete: true
      } as never
    ]
    await flushPromises()
    expect(select.findAll('option').map((o) => o.attributes('value'))).toEqual(['', 'parakeet-tdt-0.6b-v3-int8'])
    expect(select.find('option[value=""]').text()).toContain('parakeet-tdt-0.6b-v3-int8')

    wrapper.unmount()
  })

  it('文件批量面板复用共享过滤：排除仅流式与 blocked，自动选项不误显示流式 ID 且目录优先', async () => {
    const { wrapper } = await mountBatchPage()
    const runtimeStore = useRuntimeStore()
    const modelsStore = useModelsStore()
    const prefStore = usePreferenceStore()
    prefStore.preferences.audio.asrModel = ''
    modelsStore.models = []
    runtimeStore.snapshot.capabilities.asr = {
      task: 'asr',
      status: 'available',
      modelId: 'zipformer-streaming-zh-en'
    }
    runtimeStore.snapshot.models = [
      {
        id: 'zipformer-streaming-zh-en',
        version: '1',
        provider: 'sherpa-onnx',
        task: 'asr',
        verification: 'verified',
        capabilities: ['true_streaming'],
        state: 'READY',
        refCount: 0
      },
      {
        id: 'new-true-streaming-asr',
        version: '1',
        provider: 'sherpa-onnx',
        task: 'asr',
        verification: 'verified',
        capabilities: ['true_streaming'],
        state: 'READY',
        refCount: 0
      },
      {
        id: 'sensevoice-int8',
        version: '1',
        provider: 'sherpa-onnx',
        task: 'asr',
        verification: 'verified',
        capabilities: ['offline'],
        state: 'ABSENT',
        refCount: 0
      }
    ]
    await flushPromises()

    const fileSelect = wrapper.get('[data-testid="file-model"]')
    expect(fileSelect.findAll('option').map((o) => o.attributes('value'))).toEqual(['', 'sensevoice-int8'])
    expect(fileSelect.find('option[value=""]').text()).not.toContain('zipformer-streaming-zh-en')
    expect(fileSelect.find('option[value=""]').text()).toContain('sensevoice-int8')

    // 目录加载后保持已装目录优先
    modelsStore.models = [
      {
        id: 'parakeet-tdt-0.6b-v3-int8',
        version: 'v3',
        provider: 'sherpa-onnx',
        task: 'asr',
        verification: 'verified',
        capabilities: ['offline'],
        state: 'ABSENT',
        installedOnDisk: true,
        canLoad: true,
        canDelete: true
      } as never
    ]
    await flushPromises()
    expect(fileSelect.findAll('option').map((o) => o.attributes('value'))).toEqual(['', 'parakeet-tdt-0.6b-v3-int8'])

    wrapper.unmount()
  })

  it('实时结果与文件面板共用告警格式化：否定词变化中英解释清晰且不拼长英文诊断', async () => {
    const negZh = 'rewriter output rejected: the rewrite changed the number of the negation "不" from 1 to 0'
    const negEn = 'rewriter output rejected: the rewrite changed the number of the negation "not" from 2 to 1'
    const otherRejected = 'rewriter output rejected: the rewrite changed a URL'

    // 1. 实时结果（中文）
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const rtZh = await mountAsrPage('zh-CN')
    rtZh.speechStore.rawText = '我不想去'
    rtZh.speechStore.selectedText = '我不想去'
    rtZh.speechStore.warnings = [negZh, otherRejected]
    await flushPromises()
    const rtZhText = rtZh.wrapper.get('.transcript').text()
    expect(rtZhText).toContain('不')
    expect(rtZhText).toContain('出现次数')
    expect(rtZhText).toContain('保留原文')
    expect(rtZhText).not.toContain('rewriter output rejected')
    expect(rtZhText).not.toContain('the rewrite changed')
    expect(rtZhText).not.toContain('Fast')
    rtZh.wrapper.unmount()

    // 2. 实时结果（英文）
    const rtEn = await mountAsrPage('en')
    rtEn.speechStore.rawText = 'I do not want to go'
    rtEn.speechStore.selectedText = 'I do not want to go'
    rtEn.speechStore.warnings = [negEn]
    await flushPromises()
    const rtEnText = rtEn.wrapper.get('.transcript').text()
    expect(rtEnText).toContain('not')
    expect(rtEnText).toContain('meaning')
    expect(rtEnText).toContain('Original kept')
    expect(rtEnText).not.toContain('rewriter output rejected')
    expect(rtEnText).not.toContain('Fast')
    expect(rtEnText).not.toContain('保留原文')
    rtEn.wrapper.unmount()

    // 3. 文件面板（中文 & 英文）
    const batchZh = await mountBatchPage('zh-CN')
    batchZh.batchMock.emitQueue(
      queueSnap([
        batchItem({
          id: 'warn-zh',
          mode: 'smart',
          result: {
            taskId: 'tw-zh',
            filePath: '/tmp/w.wav',
            rawText: '今天不去',
            selectedText: '今天不去',
            mode: 'smart',
            segments: [{ segmentId: 1, revision: 1, startSample: 0, endSample: 16000, startMs: 0, endMs: 1000, text: '今天不去' }],
            warnings: [negZh]
          }
        })
      ])
    )
    await flushPromises()
    const warnElZh = batchZh.wrapper.get('[data-testid="item-warnings-warn-zh"]').text()
    expect(warnElZh).toContain('不')
    expect(warnElZh).toContain('出现次数')
    expect(warnElZh).not.toContain('rewriter output rejected')
    expect(warnElZh).not.toContain('Fast')
    batchZh.wrapper.unmount()
  })
})

describe('D03 全局默认文字处理模式继承与 Smart/Rewrite 结果状态', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  function setupPrefBridge(initialMode: 'raw' | 'fast' | 'smart' | 'rewrite' = 'fast') {
    let stored = createDefaultPreferences()
    stored.textProcessing.defaultMode = initialMode
    const prefBridge: PreferenceBridge = {
      getPreferences: vi.fn(async () => structuredClone(stored)),
      savePreferences: vi.fn(async (next) => {
        stored = structuredClone(next)
        return structuredClone(stored)
      }),
      listTerms: vi.fn().mockResolvedValue([]),
      upsertTerm: vi.fn(),
      deleteTerm: vi.fn().mockResolvedValue(undefined),
      toggleTerm: vi.fn(),
      getHistoryConfig: vi.fn(),
      saveHistoryConfig: vi.fn(),
      listHistory: vi.fn().mockResolvedValue([]),
      clearHistory: vi.fn().mockResolvedValue(undefined),
      deleteHistoryItem: vi.fn().mockResolvedValue(undefined),
      appendHistory: vi.fn(),
      getPermissions: vi.fn(),
      requestMicrophonePermission: vi.fn(),
      openPermissionSettings: vi.fn()
    }
    setPreferenceBridge(prefBridge)
    return {
      prefBridge,
      setStoredMode: (m: 'raw' | 'fast' | 'smart' | 'rewrite') => {
        stored = { ...stored, textProcessing: { defaultMode: m } }
      }
    }
  }

  it('异步加载与保存全局 defaultMode 后，实时、单文件与批量转写继承新默认值；同值重载不冲掉本页显式选择且互不影响', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const batchMock = createMockBatchBridge(queueSnap([]))
    setBatchBridge(batchMock.bridge)
    const { setStoredMode } = setupPrefBridge('smart')

    const { wrapper, speechStore, prefStore } = await mountAsrPage()
    const batchStore = useBatchStore()

    // 1. 初始缺省 fast；AppShell 异步加载返回 smart 后，实时与文件均跟随
    expect(speechStore.mode).toBe('fast')
    expect(batchStore.fileMode).toBe('fast')
    await prefStore.loadPreferences()
    await flushPromises()
    expect(speechStore.mode).toBe('smart')
    expect(batchStore.fileMode).toBe('smart')

    // 验证真实桥接参数携带 smart
    await speechStore.startRealtime()
    expect(mock.bridge.startRealtime).toHaveBeenLastCalledWith(expect.objectContaining({ mode: 'smart' }))
    await speechStore.stopRealtime()

    speechStore.setSelectedFile('/tmp/single.wav')
    await speechStore.startFileTranscription()
    expect(mock.bridge.transcribeFile).toHaveBeenLastCalledWith(expect.objectContaining({ mode: 'smart' }))

    await batchStore.enqueuePaths(['/tmp/batch1.wav'])
    expect(batchMock.bridge.enqueueFiles).toHaveBeenLastCalledWith(expect.objectContaining({ mode: 'smart' }))

    // 2. 实时与文件各自显式切换，互不影响；同值重载不冲掉显式选择
    await wrapper.get('[data-testid="tab-settings"]').trigger('click')
    await wrapper.get('[data-testid="mode-raw"]').trigger('click')
    expect(speechStore.mode).toBe('raw')
    expect(batchStore.fileMode).toBe('smart')

    await wrapper.get('[data-testid="tab-batch"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="file-settings-toggle"]').trigger('click')
    await wrapper.get('[data-testid="file-mode-rewrite"]').trigger('click')
    expect(batchStore.fileMode).toBe('rewrite')
    expect(speechStore.mode).toBe('raw')

    // 同值重载（仍为 smart）不冲掉本页显式选择
    await prefStore.loadPreferences()
    await flushPromises()
    expect(speechStore.mode).toBe('raw')
    expect(batchStore.fileMode).toBe('rewrite')

    // 3. 明确保存新的全局默认值 rewrite 后，实时与文件跟随，新任务使用 rewrite
    const nextPref = JSON.parse(JSON.stringify(prefStore.preferences))
    nextPref.textProcessing.defaultMode = 'rewrite'
    await prefStore.savePreferences(nextPref)
    await flushPromises()
    expect(speechStore.mode).toBe('rewrite')
    expect(batchStore.fileMode).toBe('rewrite')

    setStoredMode('rewrite')
    await batchStore.enqueuePaths(['/tmp/batch2.wav'])
    expect(batchMock.bridge.enqueueFiles).toHaveBeenLastCalledWith(expect.objectContaining({ mode: 'rewrite' }))

    wrapper.unmount()
  })

  it('异步加载或进行中全局修改不改写已开始会话、已入队设置与已完成结果，悬浮字幕始终强制原文', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)

    let resolvePick!: (files: string[]) => void
    const batchMock = createMockBatchBridge(queueSnap([]))
    vi.mocked(batchMock.bridge.pickMediaFiles).mockImplementationOnce(
      () => new Promise<string[]>((res) => { resolvePick = res })
    )
    setBatchBridge(batchMock.bridge)

    let resolveLoad!: (p: ReturnType<typeof createDefaultPreferences>) => void
    const { prefBridge } = setupPrefBridge('fast')
    vi.mocked(prefBridge.getPreferences).mockImplementationOnce(
      () => new Promise((res) => { resolveLoad = res })
    )

    const { wrapper, speechStore, prefStore } = await mountAsrPage()
    const batchStore = useBatchStore()

    // 1. 进行中实时录音：开始后全局异步加载返回 rewrite，不得改写已开始会话与结果
    const loadPromise = prefStore.loadPreferences()
    await speechStore.startRealtime()
    expect(mock.bridge.startRealtime).toHaveBeenLastCalledWith(expect.objectContaining({ mode: 'fast' }))

    const loadedRewrite = createDefaultPreferences()
    loadedRewrite.textProcessing.defaultMode = 'rewrite'
    resolveLoad(loadedRewrite)
    await loadPromise
    await flushPromises()

    // 停止时若后端未回显 mode，也不得被外部全局修改写成 rewrite
    vi.mocked(mock.bridge.stopRealtime).mockResolvedValueOnce({
      sessionId: 'rt-1-1',
      generation: 1,
      kind: 'completed',
      revision: 0,
      segmentId: 0,
      text: '完成原文',
      rawText: '完成原文',
      selectedText: '完成原文'
    })
    await speechStore.stopRealtime()
    expect(speechStore.actualMode).toBe('fast')

    // 结束后新任务才跟随新全局默认 rewrite
    expect(speechStore.mode).toBe('rewrite')

    // 2. 悬浮字幕（streaming & segmented）在全局 rewrite 下仍强制 mode: 'raw'
    speechStore.captionMode = 'streaming'
    await speechStore.startRealtime(true)
    expect(mock.bridge.startRealtime).toHaveBeenLastCalledWith(expect.objectContaining({ captions: true, mode: 'raw' }))
    await speechStore.stopRealtime()

    speechStore.captionMode = 'segmented'
    await speechStore.startRealtime(true)
    expect(mock.bridge.startRealtime).toHaveBeenLastCalledWith(expect.objectContaining({ captions: true, mode: 'raw' }))
    await speechStore.stopRealtime()

    // 3. 批量选文件等待期间全局改为 smart，已冻结的入队请求仍用 rewrite
    const pickPromise = batchStore.pickAndEnqueue()
    const nextPref = JSON.parse(JSON.stringify(prefStore.preferences))
    nextPref.textProcessing.defaultMode = 'smart'
    await prefStore.savePreferences(nextPref)
    resolvePick(['/tmp/frozen.wav'])
    await pickPromise
    expect(batchMock.bridge.enqueueFiles).toHaveBeenLastCalledWith(expect.objectContaining({ mode: 'rewrite' }))

    wrapper.unmount()
  })

  it('实时与文件结果区对成功 Smart/Rewrite 区分『已纠错/已润色』与『已检查，模型未修改文字』，失败/回退/无证据绝不误报', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)

    // 1. 实时结果（中文）
    const rtZh = await mountAsrPage('zh-CN')
    rtZh.speechStore.realtimeState = 'completed'
    rtZh.speechStore.actualMode = 'smart'
    rtZh.speechStore.rawText = '我今天去公园'
    rtZh.speechStore.rewrittenText = '我今天去公园。'
    rtZh.speechStore.selectedText = '我今天去公园。'
    await flushPromises()
    expect(rtZh.wrapper.get('[data-testid="realtime-rewrite-status"]').text()).toBe('已纠错')

    rtZh.speechStore.actualMode = 'rewrite'
    rtZh.speechStore.rewrittenText = '我今日前往公园散步。'
    rtZh.speechStore.selectedText = '我今日前往公园散步。'
    await flushPromises()
    expect(rtZh.wrapper.get('[data-testid="realtime-rewrite-status"]').text()).toBe('已润色')

    // 模型未修改文字
    rtZh.speechStore.actualMode = 'smart'
    rtZh.speechStore.rawText = '天气不错。'
    rtZh.speechStore.rewrittenText = '天气不错。'
    rtZh.speechStore.selectedText = '天气不错。'
    await flushPromises()
    expect(rtZh.wrapper.get('[data-testid="realtime-rewrite-status"]').text()).toBe('已检查，模型未修改文字')

    // 无证据（rewrittenText 为空）不误报
    rtZh.speechStore.rewrittenText = ''
    await flushPromises()
    expect(rtZh.wrapper.find('[data-testid="realtime-rewrite-status"]').exists()).toBe(false)

    // 有回退警告不误报
    rtZh.speechStore.rewrittenText = '天气不错。'
    rtZh.speechStore.warnings = ['post-processing failed: RESOURCE_EXHAUSTED']
    await flushPromises()
    expect(rtZh.wrapper.find('[data-testid="realtime-rewrite-status"]').exists()).toBe(false)
    rtZh.wrapper.unmount()

    // 2. 实时结果（英文）
    const rtEn = await mountAsrPage('en')
    rtEn.speechStore.realtimeState = 'completed'
    rtEn.speechStore.actualMode = 'smart'
    rtEn.speechStore.rawText = 'hello world'
    rtEn.speechStore.rewrittenText = 'Hello, world.'
    rtEn.speechStore.selectedText = 'Hello, world.'
    await flushPromises()
    expect(rtEn.wrapper.get('[data-testid="realtime-rewrite-status"]').text()).toBe('Corrected')

    rtEn.speechStore.actualMode = 'rewrite'
    rtEn.speechStore.rewrittenText = 'Hello, world!'
    rtEn.speechStore.selectedText = 'Hello, world!'
    await flushPromises()
    expect(rtEn.wrapper.get('[data-testid="realtime-rewrite-status"]').text()).toBe('Rewritten')

    rtEn.speechStore.rawText = 'Hello, world!'
    await flushPromises()
    expect(rtEn.wrapper.get('[data-testid="realtime-rewrite-status"]').text()).toBe('Checked, no text changed')
    rtEn.wrapper.unmount()

    // 3. 文件结果区（中文）
    const batchZh = await mountBatchPage('zh-CN')
    batchZh.batchMock.emitQueue(
      queueSnap([
        batchItem({
          id: 'b-smart-changed',
          mode: 'smart',
          result: {
            taskId: 't1',
            filePath: '/tmp/1.wav',
            rawText: '原文测试',
            rewrittenText: '原文测试。',
            selectedText: '原文测试。',
            mode: 'smart',
            segments: [],
            warnings: []
          }
        }),
        batchItem({
          id: 'b-rewrite-same',
          mode: 'rewrite',
          result: {
            taskId: 't2',
            filePath: '/tmp/2.wav',
            rawText: '已是完整句子。',
            rewrittenText: '已是完整句子。',
            selectedText: '已是完整句子。',
            mode: 'rewrite',
            segments: [],
            warnings: []
          }
        }),
        batchItem({
          id: 'b-no-evidence',
          mode: 'smart',
          result: {
            taskId: 't3',
            filePath: '/tmp/3.wav',
            rawText: '无证据',
            selectedText: '无证据',
            mode: 'smart',
            segments: [],
            warnings: []
          }
        }),
        batchItem({
          id: 'b-fallback',
          mode: 'smart',
          result: {
            taskId: 't4',
            filePath: '/tmp/4.wav',
            rawText: '回退测试',
            rewrittenText: '回退测试。',
            selectedText: '回退测试',
            mode: 'smart',
            segments: [],
            warnings: ['rewriter output rejected: the rewrite changed a URL']
          }
        })
      ])
    )
    await flushPromises()

    await batchZh.wrapper.get('[data-testid="batch-item-b-smart-changed"] button').trigger('click')
    expect(batchZh.wrapper.get('[data-testid="batch-rewrite-status-b-smart-changed"]').text()).toBe('已纠错')

    await batchZh.wrapper.get('[data-testid="batch-item-b-rewrite-same"] button').trigger('click')
    expect(batchZh.wrapper.get('[data-testid="batch-rewrite-status-b-rewrite-same"]').text()).toBe('已检查，模型未修改文字')

    await batchZh.wrapper.get('[data-testid="batch-item-b-no-evidence"] button').trigger('click')
    expect(batchZh.wrapper.find('[data-testid="batch-rewrite-status-b-no-evidence"]').exists()).toBe(false)

    await batchZh.wrapper.get('[data-testid="batch-item-b-fallback"] button').trigger('click')
    expect(batchZh.wrapper.find('[data-testid="batch-rewrite-status-b-fallback"]').exists()).toBe(false)

    batchZh.wrapper.unmount()
  })

  it('实时请求智能但实际返回 fast 且无 warning 时标明已回退快速，不误标智能完成', async () => {
    const mock = createMockBridge()
    vi.mocked(mock.bridge.stopRealtime).mockResolvedValueOnce({
      sessionId: 'rt-1-1',
      generation: 1,
      kind: 'completed',
      revision: 0,
      segmentId: 0,
      text: '快速纠错文本',
      rawText: '快速纠错文本',
      selectedText: '快速纠错文本',
      mode: 'fast',
      warnings: []
    })
    setSpeechBridge(mock.bridge)

    // 中文
    const rtZh = await mountAsrPage('zh-CN')
    rtZh.speechStore.mode = 'smart'
    await rtZh.speechStore.startRealtime()
    expect((rtZh.speechStore as unknown as { activeRequestedMode: string }).activeRequestedMode).toBe('smart')
    await rtZh.speechStore.stopRealtime()
    await flushPromises()
    expect(rtZh.speechStore.actualMode).toBe('fast')
    expect(rtZh.wrapper.find('[data-testid="realtime-rewrite-status"]').exists()).toBe(false)
    expect(rtZh.wrapper.get('[data-testid="realtime-fallback-status"]').text()).toContain('智能纠错未完成，已改用快速纠错')
    rtZh.wrapper.unmount()

    // 英文
    vi.mocked(mock.bridge.stopRealtime).mockResolvedValueOnce({
      sessionId: 'rt-1-1',
      generation: 1,
      kind: 'completed',
      revision: 0,
      segmentId: 0,
      text: 'Fast text',
      rawText: 'Fast text',
      selectedText: 'Fast text',
      mode: 'fast',
      warnings: []
    })
    const rtEn = await mountAsrPage('en')
    rtEn.speechStore.mode = 'smart'
    await rtEn.speechStore.startRealtime()
    await rtEn.speechStore.stopRealtime()
    await flushPromises()
    expect(rtEn.wrapper.find('[data-testid="realtime-rewrite-status"]').exists()).toBe(false)
    expect(rtEn.wrapper.get('[data-testid="realtime-fallback-status"]').text()).toContain('Smart correction failed. Quick correction was used.')
    rtEn.wrapper.unmount()
  })

  it('存在真实 rewrittenText、无回退且 selectedText 与 rewrittenText 不同时，实时与批量均显示保守中性说明（中英文）', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)

    // 1. 实时（中文）
    const rtZh = await mountAsrPage('zh-CN')
    rtZh.speechStore.realtimeState = 'completed'
    ;(rtZh.speechStore as unknown as { activeRequestedMode: string }).activeRequestedMode = 'smart'
    rtZh.speechStore.actualMode = 'smart'
    rtZh.speechStore.rawText = 'hello voxkite'
    rtZh.speechStore.rewrittenText = 'Hello, voxkite.'
    rtZh.speechStore.selectedText = 'Hello, Voxkite.'
    rtZh.speechStore.warnings = []
    await flushPromises()
    expect(rtZh.wrapper.get('[data-testid="realtime-rewrite-status"]').text()).toBe('模型已处理，最终文本有调整')
    rtZh.wrapper.unmount()

    // 2. 实时（英文）
    const rtEn = await mountAsrPage('en')
    rtEn.speechStore.realtimeState = 'completed'
    ;(rtEn.speechStore as unknown as { activeRequestedMode: string }).activeRequestedMode = 'rewrite'
    rtEn.speechStore.actualMode = 'rewrite'
    rtEn.speechStore.rawText = 'hello voxkite'
    rtEn.speechStore.rewrittenText = 'Hello, voxkite!'
    rtEn.speechStore.selectedText = 'Hello, Voxkite!'
    rtEn.speechStore.warnings = []
    await flushPromises()
    expect(rtEn.wrapper.get('[data-testid="realtime-rewrite-status"]').text()).toBe('Processed by model; final text adjusted')
    rtEn.wrapper.unmount()

    // 3. 批量（中文 & 英文）
    const batchZh = await mountBatchPage('zh-CN')
    batchZh.batchMock.emitQueue(
      queueSnap([
        batchItem({
          id: 'b-adjusted-zh',
          mode: 'smart',
          result: {
            taskId: 't-adj-zh',
            filePath: '/tmp/adj.wav',
            rawText: 'hello voxkite',
            rewrittenText: 'Hello, voxkite.',
            selectedText: 'Hello, Voxkite.',
            mode: 'smart',
            segments: [],
            warnings: []
          }
        })
      ])
    )
    await flushPromises()
    expect(batchZh.wrapper.get('[data-testid="batch-rewrite-status-b-adjusted-zh"]').text()).toBe('模型已处理，最终文本有调整')
    batchZh.wrapper.unmount()

    const batchEn = await mountBatchPage('en')
    batchEn.batchMock.emitQueue(
      queueSnap([
        batchItem({
          id: 'b-adjusted-en',
          mode: 'rewrite',
          result: {
            taskId: 't-adj-en',
            filePath: '/tmp/adj-en.wav',
            rawText: 'hello voxkite',
            rewrittenText: 'Hello, voxkite!',
            selectedText: 'Hello, Voxkite!',
            mode: 'rewrite',
            segments: [],
            warnings: []
          }
        })
      ])
    )
    await flushPromises()
    expect(batchEn.wrapper.get('[data-testid="batch-rewrite-status-b-adjusted-en"]').text()).toBe('Processed by model; final text adjusted')
    batchEn.wrapper.unmount()
  })

  it('D03 实时与文件模式选择显示模型状态提示（中英），且保护拦截低干扰区分服务故障', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const rtZh = await mountAsrPage('zh-CN')
    const runtime = useRuntimeStore()
    runtime.applySnapshot({
      ...createEmptySnapshot(),
      connState: 'connected',
      ownership: 'managed',
      healthy: true,
      ready: true,
      capabilities: {
        ...createEmptySnapshot().capabilities,
        text: { task: 'text', status: 'available' }
      },
      models: []
    })

    await rtZh.wrapper.get('[data-testid="tab-settings"]').trigger('click')
    await rtZh.wrapper.get('[data-testid="mode-smart"]').trigger('click')
    await flushPromises()
    const rtHint = rtZh.wrapper.get('[data-testid="rewrite-model-hint"]')
    expect(rtHint.text()).toContain('自动')
    expect(rtHint.text()).toContain('首次使用时按需加载')
    expect(rtHint.text()).not.toContain('未加载')
    expect(rtHint.text()).not.toContain('已加载')

    // 实时结果：保护拦截低干扰 vs 服务故障告警
    await rtZh.wrapper.get('[data-testid="tab-realtime"]').trigger('click')
    rtZh.speechStore.rawText = '我不想去'
    rtZh.speechStore.selectedText = '我不想去'
    rtZh.speechStore.warnings = ['rewriter output rejected: the rewrite changed the number of the negation "不" from 1 to 0']
    await flushPromises()
    expect(rtZh.wrapper.get('[data-testid="realtime-protection-notice"]').text()).toContain('保留原文')
    expect(rtZh.wrapper.get('[data-testid="realtime-protection-notice"]').text()).not.toContain('rewriter output rejected')
    expect(rtZh.wrapper.find('[data-testid="realtime-service-warning"]').exists()).toBe(false)

    rtZh.speechStore.warnings = ['post-processing failed: RESOURCE_EXHAUSTED']
    await flushPromises()
    expect(rtZh.wrapper.get('[data-testid="realtime-service-warning"]').text()).toContain('RESOURCE_EXHAUSTED')
    expect(rtZh.wrapper.find('[data-testid="realtime-protection-notice"]').exists()).toBe(false)
    rtZh.wrapper.unmount()

    // 文件面板：英文模式提示 + 保护拦截低干扰 vs 服务故障
    const batchEn = await mountBatchPage('en')
    const batchRuntime = useRuntimeStore()
    batchRuntime.applySnapshot({
      ...createEmptySnapshot(),
      connState: 'connected',
      ownership: 'managed',
      healthy: true,
      ready: true,
      capabilities: {
        ...createEmptySnapshot().capabilities,
        text: { task: 'text', status: 'missing' }
      }
    })
    await batchEn.wrapper.get('[data-testid="file-settings-toggle"]').trigger('click')
    await batchEn.wrapper.get('[data-testid="file-mode-rewrite"]').trigger('click')
    await flushPromises()
    expect(batchEn.wrapper.get('[data-testid="rewrite-model-hint"]').text()).toContain('keep original')

    batchEn.batchMock.emitQueue(
      queueSnap([
        batchItem({
          id: 'prot-en',
          mode: 'smart',
          result: {
            taskId: 'tp-en',
            filePath: '/tmp/p.wav',
            rawText: 'Do not go',
            selectedText: 'Do not go',
            mode: 'smart',
            segments: [],
            warnings: ['rewriter output rejected: the rewrite changed the number of the negation "not" from 1 to 0']
          }
        })
      ])
    )
    await flushPromises()
    const protWarn = batchEn.wrapper.get('[data-testid="item-warnings-prot-en"]')
    expect(protWarn.attributes('data-warning-kind')).toBe('protection')
    expect(protWarn.text()).toContain('Original kept')
    expect(protWarn.text()).not.toContain('rewriter output rejected')
    batchEn.wrapper.unmount()
  })

  it('D03 联调组合：text=available 且 snapshot.models 为 verified+ABSENT 时，以实际模型库或 rewrite llmStatus 区分已装与缺失', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore } = await mountAsrPage('zh-CN')
    const runtime = useRuntimeStore()
    const modelsStore = useModelsStore()
    const prefStore = usePreferenceStore()
    const rewriteStore = useRewriteStore()

    // 真实主控场景：capabilities.text.status 始终为 available，snapshot.models 中 Q8 为 verified + ABSENT（仅内存未加载）
    runtime.applySnapshot({
      ...createEmptySnapshot(),
      connState: 'connected',
      ownership: 'managed',
      healthy: true,
      ready: true,
      capabilities: {
        ...createEmptySnapshot().capabilities,
        text: { task: 'text', status: 'available' }
      },
      models: [
        {
          id: 'qwen3-0.6b-q8_0',
          version: '1.0.0',
          provider: 'llamacpp',
          task: 'llm',
          verification: 'verified',
          capabilities: ['text'],
          state: 'ABSENT',
          refCount: 0
        }
      ]
    })
    prefStore.preferences.audio.llmModel = 'qwen3-0.6b-q8_0'

    await wrapper.get('[data-testid="tab-settings"]').trigger('click')
    await wrapper.get('[data-testid="mode-smart"]').trigger('click')

    // 组合 A：模型库中 Q8 installedOnDisk=true -> 视为已安装但未加载，提示首次按需加载可能等待
    modelsStore.models = [
      {
        id: 'qwen3-0.6b-q8_0',
        version: '1.0.0',
        provider: 'llamacpp',
        task: 'llm',
        abilityGroup: 'text',
        verification: 'verified',
        capabilities: ['text'],
        license: 'Apache-2.0',
        commercialUse: 'allowed',
        redistribution: 'allowed',
        archiveSizeBytes: 100,
        state: 'INSTALLED',
        refCount: 0,
        recommended: true,
        requiredForOnboarding: false,
        requiresLicenseConfirm: false,
        commercialWarning: false,
        approvedForBasic: true,
        defaultForAbility: true,
        installedOnDisk: true,
        diskSizeBytes: 100,
        downloadable: false,
        canLoad: true,
        canUnload: false,
        canDelete: true,
        leaseProtected: false
      }
    ]
    await flushPromises()
    expect(wrapper.get('[data-testid="rewrite-model-hint"]').text()).toContain('qwen3-0.6b-q8_0')
    expect(wrapper.get('[data-testid="rewrite-model-hint"]').text()).toContain('首次使用时按需加载')
    expect(wrapper.get('[data-testid="rewrite-model-hint"]').text()).not.toContain('未加载')
    expect(wrapper.get('[data-testid="rewrite-model-hint"]').text()).not.toContain('缺失')

    // 组合 A2：自动模式下 textCap.modelId 解析为缺失的 model-A，即使已安装 model-B (Q8)，也不能提示 model-A 可加载
    prefStore.preferences.audio.llmModel = ''
    runtime.applySnapshot({
      ...runtime.snapshot,
      capabilities: {
        ...runtime.snapshot.capabilities,
        text: { task: 'text', status: 'available', modelId: 'model-A' }
      }
    })
    await flushPromises()
    expect(wrapper.get('[data-testid="rewrite-model-hint"]').text()).toContain('model-A')
    expect(wrapper.get('[data-testid="rewrite-model-hint"]').text()).toContain('缺失或不可用')
    expect(wrapper.get('[data-testid="rewrite-model-hint"]').text()).not.toContain('按需加载')
    prefStore.preferences.audio.llmModel = 'qwen3-0.6b-q8_0'
    runtime.applySnapshot({
      ...runtime.snapshot,
      capabilities: {
        ...runtime.snapshot.capabilities,
        text: { task: 'text', status: 'available' }
      }
    })

    // 组合 B：模型库中 Q8 installedOnDisk=false, state=ABSENT -> 即使 snapshot 为 verified+ABSENT 与 text=available，仍提示缺失/不可用
    modelsStore.models = [
      {
        ...modelsStore.models[0],
        installedOnDisk: false,
        state: 'ABSENT'
      }
    ]
    await flushPromises()
    expect(wrapper.get('[data-testid="rewrite-model-hint"]').text()).toContain('缺失或不可用')
    expect(wrapper.get('[data-testid="rewrite-model-hint"]').text()).toContain('保留原文')

    // 组合 C：目录未加载时，后端准确的 rewriteStore.capabilities.llmStatus='missing' 也能识别缺失
    modelsStore.models = []
    rewriteStore.capabilities = {
      ...rewriteStore.capabilities,
      serviceConnected: true,
      llmAvailable: false,
      llmStatus: 'missing'
    }
    await flushPromises()
    expect(wrapper.get('[data-testid="rewrite-model-hint"]').text()).toContain('缺失或不可用')
    wrapper.unmount()
  })

  it('D07 字幕会话保持 mode raw、无新启动请求字段，实时与完成优先显示处理稿并保留原文切换与时间轴', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore } = await mountAsrPage('zh-CN')

    await wrapper.get('[data-testid="start-captions"]').trigger('click')
    await flushPromises()

    expect(mock.bridge.startRealtime).toHaveBeenCalledTimes(1)
    const req = vi.mocked(mock.bridge.startRealtime).mock.calls[0]?.[0]
    expect(req?.mode).toBe('raw')
    expect(req?.captions).toBe(true)
    expect('captionPunctuation' in (req ?? {})).toBe(false)

    // 实时分段事件：text 为标点处理稿，rawText 为原文，带样本起止时间
    mock.emitFinal({
      sessionId: 'rt-1-1',
      generation: 1,
      kind: 'final',
      revision: 1,
      segmentId: 1,
      text: '你好，世界。',
      rawText: '你好 世界',
      startSample: 16000,
      endSample: 32000
    })
    await flushPromises()

    // 优先显示处理稿
    expect(speechStore.resultViewTab).toBe('selected')
    expect(wrapper.text()).toContain('你好，世界。')
    expect(speechStore.rawText).toBe('你好 世界')
    expect(speechStore.selectedText).toBe('你好，世界。')

    // 切换到原文视图保留原文与时间轴
    const rawBtn = wrapper.findAll('button').find((b) => b.text().trim() === '原文')
    expect(rawBtn).toBeDefined()
    await rawBtn!.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('你好 世界')
    expect(wrapper.text()).toContain('00:01')

    // 切回处理稿后停止完成：保留 selectedText 与 rawText/segments
    speechStore.resultViewTab = 'selected'
    vi.mocked(mock.bridge.stopRealtime).mockResolvedValueOnce({
      sessionId: 'rt-1-1',
      generation: 1,
      kind: 'completed',
      revision: 0,
      segmentId: 0,
      text: '你好，世界。',
      rawText: '你好 世界',
      selectedText: '你好，世界。',
      mode: 'raw',
      segments: [
        {
          segmentId: 1,
          revision: 1,
          startSample: 16000,
          endSample: 32000,
          startMs: 1000,
          endMs: 2000,
          text: '你好 世界'
        }
      ],
      warnings: []
    })
    await wrapper.get('[data-testid="btn-stop-realtime"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('你好，世界。')
    speechStore.resultViewTab = 'raw'
    await flushPromises()
    expect(wrapper.text()).toContain('你好 世界')
    expect(wrapper.text()).toContain('00:01')
    wrapper.unmount()
  })

  it('D07 录音中显示开始时锁定的标点策略（中英），分段 accurate 不宣称 SenseVoice', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, pinia } = await mountAsrPage('zh-CN')
    const prefStore = usePreferenceStore(pinia)
    prefStore.preferences.audio.captionPunctuation = 'auto'

    await wrapper.get('[data-testid="start-captions"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="tab-settings"]').trigger('click')
    await flushPromises()

    const statusLine = wrapper.get('[data-testid="caption-active-status"]').text()
    expect(statusLine).toContain('自动补标点')
    expect(statusLine).not.toContain('保留原文')

    // 录音中修改偏好不影响已锁定策略显示
    prefStore.preferences.audio.captionPunctuation = 'raw'
    await flushPromises()
    expect(wrapper.get('[data-testid="caption-active-status"]').text()).toContain('自动补标点')

    await wrapper.get('[data-testid="btn-cancel-realtime"]').trigger('click')
    await flushPromises()
    wrapper.unmount()

    // 英文 + 分段字幕 accurate
    const mockEn = createMockBridge()
    setSpeechBridge(mockEn.bridge)
    const enPage = await mountAsrPage('en')
    const enPref = usePreferenceStore(enPage.pinia)
    enPref.preferences.audio.captionPunctuation = 'accurate'
    enPage.speechStore.captionMode = 'segmented'
    await enPage.wrapper.get('[data-testid="start-captions"]').trigger('click')
    await flushPromises()
    await enPage.wrapper.get('[data-testid="tab-settings"]').trigger('click')
    await flushPromises()

    const enStatus = enPage.wrapper.get('[data-testid="caption-active-status"]').text()
    expect(enStatus).toContain('Accurate')
    expect(enStatus).not.toContain('SenseVoice')
    expect(enStatus).not.toContain('Verbatim')
    enPage.wrapper.unmount()
  })

  it('D07 onASRFinal 异步晚于新段 partial 时保留新预览，乱序 final 按时间轴与 segmentId 有序去重', async () => {
    const mock = createMockBridge()
    setSpeechBridge(mock.bridge)
    const { wrapper, speechStore } = await mountAsrPage('zh-CN')

    await wrapper.get('[data-testid="start-captions"]').trigger('click')
    await flushPromises()

    // 1) 新段 2 的 partial 先到，随后旧段 1 的 final 晚到 -> 必须保留段 2 的 partial 预览
    mock.emitPartial({
      sessionId: 'rt-1-1',
      generation: 1,
      kind: 'partial',
      revision: 1,
      segmentId: 2,
      text: '正在说第二句',
      startSample: 32000,
      endSample: 40000
    })
    await flushPromises()

    mock.emitFinal({
      sessionId: 'rt-1-1',
      generation: 1,
      kind: 'final',
      revision: 1,
      segmentId: 1,
      text: '第一句。',
      rawText: '第一句',
      startSample: 16000,
      endSample: 30000
    })
    await flushPromises()

    expect(speechStore.partialSegment?.segmentId).toBe(2)
    expect(speechStore.partialSegment?.text).toBe('正在说第二句')

    // 2) 乱序 final：先收到段 3，再收到段 2，最后收到段 2 的旧 revision=1（当前已是 revision=2）
    mock.emitFinal({
      sessionId: 'rt-1-1',
      generation: 1,
      kind: 'final',
      revision: 1,
      segmentId: 3,
      text: '第三句。',
      rawText: '第三句',
      startSample: 48000,
      endSample: 60000
    })
    mock.emitFinal({
      sessionId: 'rt-1-1',
      generation: 1,
      kind: 'final',
      revision: 2,
      segmentId: 2,
      text: '第二句，新版。',
      rawText: '第二句 新版',
      startSample: 32000,
      endSample: 45000
    })
    // 段 2 的同段 final（revision=2）到达后应清除段 2 的 partial
    expect(speechStore.partialSegment).toBeNull()

    // 迟到的段 2 旧 revision=1 不得覆盖 revision=2
    mock.emitFinal({
      sessionId: 'rt-1-1',
      generation: 1,
      kind: 'final',
      revision: 1,
      segmentId: 2,
      text: '第二句旧版。',
      rawText: '第二句旧版',
      startSample: 32000,
      endSample: 45000
    })
    await flushPromises()

    expect(speechStore.finalSegments.map((s) => s.segmentId)).toEqual([1, 2, 3])
    expect(speechStore.rawText).toBe('第一句 第二句 新版 第三句')
    expect(speechStore.selectedText).toBe('第一句。 第二句，新版。 第三句。')
    wrapper.unmount()
  })
})
