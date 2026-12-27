import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import TextPage from '@/pages/TextPage.vue'
import ModeSelector from '@/components/ModeSelector.vue'
import { createDesktopI18n } from '@/locales'
import { setRewriteBridge, type RewriteBridge } from '@/services/rewrite'
import { setRuntimeBridge, type RuntimeBridge } from '@/services/runtime'
import { createEmptySnapshot, useRuntimeStore } from '@/stores/runtime'
import { useRewriteStore } from '@/stores/rewrite'
import type { ProcessTextRequest, ProcessTextResult, RewriteCapabilities } from '@/types/rewrite'

function createDeferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function makeTextResult(req: ProcessTextRequest, selectedText: string): ProcessTextResult {
  return {
    taskId: req.taskId ?? 'task-deferred',
    requestedMode: req.mode,
    actualMode: req.mode,
    rawText: req.text,
    normalizedText: selectedText,
    selectedText,
    warnings: [],
    llmInvoked: false,
    durationMs: 12
  }
}

function installClipboardMock() {
  const writeText = vi.fn(async (_text: string) => {})
  Object.defineProperty(navigator, 'clipboard', {
    value: { writeText },
    configurable: true
  })
  return writeText
}

function createMockRuntimeBridge(): RuntimeBridge {
  const snap = createEmptySnapshot()
  snap.connState = 'connected'
  snap.capabilities.text = { task: 'text', status: 'available' }
  return {
    connect: vi.fn(async () => snap),
    connectOrStart: vi.fn(async () => snap),
    snapshot: vi.fn(async () => snap),
    capabilities: vi.fn(async () => snap.capabilities),
    startManaged: vi.fn(async () => snap),
    stopManaged: vi.fn(async () => snap),
    forceStopManaged: vi.fn(async () => snap),
    restartManaged: vi.fn(async () => snap),
    releaseIdleModels: vi.fn(async () => ({ released: [] })),
    onEvent: () => () => {}
  }
}

function createMockRewriteBridge(overrides?: Partial<RewriteBridge>): RewriteBridge {
  const defaultCaps: RewriteCapabilities = {
    defaultMode: 'fast',
    modes: ['raw', 'fast', 'smart', 'rewrite'],
    styles: [
      { value: '', label: '自然' },
      { value: 'formal', label: '正式' },
      { value: 'concise', label: '简洁' },
      { value: 'casual', label: '日常' }
    ],
    serviceConnected: true,
    llmAvailable: false,
    llmStatus: 'missing',
    reason: '本地 LLM 模型未安装'
  }
  return {
    getCapabilities: vi.fn(async () => defaultCaps),
    processText: vi.fn(async (req: ProcessTextRequest): Promise<ProcessTextResult> => ({
      taskId: req.taskId ?? 'task-1',
      requestedMode: req.mode,
      actualMode: req.mode,
      rawText: req.text,
      normalizedText: '我们今天先把 Redis 连接池修一下。',
      selectedText: '我们今天先把 Redis 连接池修一下。',
      warnings: [],
      llmInvoked: req.mode === 'smart' || req.mode === 'rewrite',
      durationMs: 12
    })),
    cancel: vi.fn(async () => true),
    ...overrides
  }
}

describe('Voxkite Desktop V2 UI04 TextPage & ModeSelector (D05)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    setRuntimeBridge(createMockRuntimeBridge())
  })

  it('默认选择 Fast 模式，标注默认 与需要本地文本模型 提示，且不覆盖原文', async () => {
    const bridge = createMockRewriteBridge()
    setRewriteBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    useRuntimeStore().applySnapshot({
      ...createEmptySnapshot(),
      connState: 'connected',
      capabilities: {
        ...createEmptySnapshot().capabilities,
        text: { task: 'text', status: 'available' }
      }
    })

    const wrapper = mount(TextPage, {
      global: {
        plugins: [pinia, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    // 默认选中 fast，且显示「默认」和「需要本地文本模型」提示
    const fastBtn = wrapper.get('[data-testid="mode-option-fast"]')
    expect(fastBtn.attributes('aria-checked')).toBe('true')
    expect(fastBtn.text()).toContain('默认')
    expect(wrapper.get('[data-testid="mode-option-smart"]').text()).toContain('需要本地文本模型')
    expect(wrapper.get('[data-testid="llm-capability-hint"]').text()).toContain('安装文本模型后可使用智能纠错和润色')

    // 输入原文并处理
    const rawInput = '嗯 我们今天先把 redis 连接池修一下'
    await wrapper.get('[data-testid="raw-text-input"]').setValue(rawInput)
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()

    expect(bridge.processText).toHaveBeenCalledWith(
      expect.objectContaining({
        text: rawInput,
        mode: 'fast'
      })
    )
    // 原文输入框不被覆盖
    expect((wrapper.get('[data-testid="raw-text-input"]').element as HTMLTextAreaElement).value).toBe(rawInput)
    expect(wrapper.get('[data-testid="result-output"]').text()).toContain('我们今天先把 Redis 连接池修一下。')
    expect(wrapper.get('[data-testid="llm-invoked-badge"]').text()).toContain('未调用 LLM')

    // 切换查看原文与处理结果
    await wrapper.get('[data-testid="view-raw-btn"]').trigger('click')
    expect(wrapper.get('[data-testid="result-output"]').text()).toContain(rawInput)
    await wrapper.get('[data-testid="view-processed-btn"]').trigger('click')
    expect(wrapper.get('[data-testid="result-output"]').text()).toContain('我们今天先把 Redis 连接池修一下。')
  })

  it('Smart/Rewrite 降级时显示实际模式与降级原因提示条', async () => {
    const bridge = createMockRewriteBridge({
      processText: vi.fn(async (req): Promise<ProcessTextResult> => ({
        taskId: req.taskId ?? 'task-fb',
        requestedMode: 'smart',
        actualMode: 'fast',
        rawText: req.text,
        normalizedText: '快速纠错后的文本。',
        selectedText: '快速纠错后的文本。',
        warnings: ['本地 LLM 模型不可用，已安全回退'],
        fallbackReason: '本地 LLM 模型不可用，已安全回退',
        llmInvoked: true,
        durationMs: 25
      }))
    })
    setRewriteBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const wrapper = mount(TextPage, {
      global: {
        plugins: [pinia, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    await wrapper.get('[data-testid="mode-option-smart"]').trigger('click')
    await wrapper.get('[data-testid="raw-text-input"]').setValue('测试降级文本')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="fallback-banner"]').text()).toContain('本地 LLM 模型不可用，已安全回退')
    expect(wrapper.get('[data-testid="actual-mode-badge"]').text()).toContain('快速纠错 (fast)')
    expect(wrapper.get('[data-testid="result-output"]').text()).toContain('快速纠错后的文本。')
  })

  it('支持处理中取消请求与可重试错误态展示', async () => {
    let rejectPending: ((reason?: unknown) => void) | null = null
    const cancelSpy = vi.fn(async () => {
      if (rejectPending) {
        rejectPending({ code: 'CANCELLED', message: '文本处理已取消', retryable: true })
      }
      return true
    })
    const bridge = createMockRewriteBridge({
      processText: vi.fn(
        () =>
          new Promise<ProcessTextResult>((_resolve, reject) => {
            rejectPending = reject
          })
      ),
      cancel: cancelSpy
    })
    setRewriteBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const wrapper = mount(TextPage, {
      global: {
        plugins: [pinia, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    await wrapper.get('[data-testid="raw-text-input"]').setValue('待取消文本')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()

    // 处理中显示取消按钮
    const cancelBtn = wrapper.get('[data-testid="cancel-process-btn"]')
    await cancelBtn.trigger('click')
    await flushPromises()

    expect(cancelSpy).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="error-banner"]').text()).toContain('文本处理已取消')
    expect(wrapper.get('[data-testid="retry-btn"]').exists()).toBe(true)
  })

  it('处理 A 时编辑为 B，A 迟到结果不可显示或复制', async () => {
    const writeText = installClipboardMock()
    const pendingA = createDeferred<ProcessTextResult>()
    const bridge = createMockRewriteBridge({
      processText: vi.fn(() => pendingA.promise)
    })
    setRewriteBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const store = useRewriteStore(pinia)
    const wrapper = mount(TextPage, {
      global: {
        plugins: [pinia, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    await wrapper.get('[data-testid="raw-text-input"]').setValue('文本A')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()
    expect(store.processing).toBe(true)

    // 处理中不禁用输入：编辑为 B 后，A 的响应绑定立即失效
    const rawInput = wrapper.get('[data-testid="raw-text-input"]')
    expect((rawInput.element as HTMLTextAreaElement).disabled).toBe(false)
    await rawInput.setValue('文本B')

    pendingA.resolve(makeTextResult({ text: '文本A', mode: 'fast' }, '结果A'))
    await flushPromises()

    expect(store.result).toBeNull()
    expect(store.displayedText).toBe('')
    expect(wrapper.get('[data-testid="result-output"]').text()).not.toContain('结果A')
    const copyBtn = wrapper.get('[data-testid="copy-result-btn"]')
    expect((copyBtn.element as HTMLButtonElement).disabled).toBe(true)
    await copyBtn.trigger('click')
    expect(writeText).not.toHaveBeenCalledWith('结果A')
  })

  it('成功 A 后编辑 B、提交失败不可复制 A', async () => {
    const writeText = installClipboardMock()
    const processText = vi
      .fn()
      .mockImplementationOnce(async (req: ProcessTextRequest) =>
        makeTextResult(req, '结果A')
      )
      .mockImplementationOnce(async () => {
        throw { code: 'INTERNAL', message: '提交失败', retryable: true }
      })
    const bridge = createMockRewriteBridge({ processText })
    setRewriteBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const store = useRewriteStore(pinia)
    const wrapper = mount(TextPage, {
      global: {
        plugins: [pinia, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    await wrapper.get('[data-testid="raw-text-input"]').setValue('文本A')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()
    expect(store.displayedText).toBe('结果A')

    // 编辑为 B 的瞬间，A 结果立即失效
    await wrapper.get('[data-testid="raw-text-input"]').setValue('文本B')
    expect(store.result).toBeNull()
    expect(store.displayedText).toBe('')
    expect(wrapper.get('[data-testid="result-output"]').text()).not.toContain('结果A')
    expect(
      (wrapper.get('[data-testid="copy-result-btn"]').element as HTMLButtonElement).disabled
    ).toBe(true)

    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="error-banner"]').text()).toContain('提交失败')
    expect(store.result).toBeNull()
    expect(store.displayedText).toBe('')
    expect(wrapper.get('[data-testid="result-output"]').text()).not.toContain('结果A')
    await wrapper.get('[data-testid="copy-result-btn"]').trigger('click')
    expect(writeText).not.toHaveBeenCalledWith('结果A')
  })

  it('成功 A 后编辑 B、提交 B 取消后迟到结果不可复制 A 或 B', async () => {
    const writeText = installClipboardMock()
    const pendingB = createDeferred<ProcessTextResult>()
    const processText = vi
      .fn()
      .mockImplementationOnce(async (req: ProcessTextRequest) =>
        makeTextResult(req, '结果A')
      )
      .mockImplementationOnce(() => pendingB.promise)
    const cancel = vi.fn(async () => true)
    const bridge = createMockRewriteBridge({ processText, cancel })
    setRewriteBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const store = useRewriteStore(pinia)
    const wrapper = mount(TextPage, {
      global: {
        plugins: [pinia, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    await wrapper.get('[data-testid="raw-text-input"]').setValue('文本A')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()
    expect(store.displayedText).toBe('结果A')

    await wrapper.get('[data-testid="raw-text-input"]').setValue('文本B')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()
    expect(store.processing).toBe(true)

    await wrapper.get('[data-testid="cancel-process-btn"]').trigger('click')
    await flushPromises()
    expect(cancel).toHaveBeenCalledTimes(1)
    // 取消立即生效：旧响应失效，不可复制 A
    expect(store.processing).toBe(false)
    expect(store.displayedText).toBe('')
    await wrapper.get('[data-testid="copy-result-btn"]').trigger('click')
    expect(writeText).not.toHaveBeenCalledWith('结果A')

    pendingB.resolve(makeTextResult({ text: '文本B', mode: 'fast' }, '结果B'))
    await flushPromises()

    expect(store.result).toBeNull()
    expect(store.displayedText).toBe('')
    expect(wrapper.get('[data-testid="result-output"]').text()).not.toContain('结果A')
    expect(wrapper.get('[data-testid="result-output"]').text()).not.toContain('结果B')
    await wrapper.get('[data-testid="copy-result-btn"]').trigger('click')
    expect(writeText).not.toHaveBeenCalledWith('结果A')
    expect(writeText).not.toHaveBeenCalledWith('结果B')
  })

  it('取消后立即提交新任务，旧任务迟到与 finally 不破坏新任务', async () => {
    const writeText = installClipboardMock()
    const pendingA = createDeferred<ProcessTextResult>()
    const pendingB = createDeferred<ProcessTextResult>()
    const processText = vi
      .fn()
      .mockImplementationOnce(() => pendingA.promise)
      .mockImplementationOnce(() => pendingB.promise)
    const cancel = vi.fn(async () => true)
    const bridge = createMockRewriteBridge({ processText, cancel })
    setRewriteBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const store = useRewriteStore(pinia)
    const wrapper = mount(TextPage, {
      global: {
        plugins: [pinia, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    await wrapper.get('[data-testid="raw-text-input"]').setValue('文本A')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="cancel-process-btn"]').trigger('click')
    await flushPromises()
    expect(store.processing).toBe(false)

    // 旧任务尚未终结即可提交 B；A 迟到终结不得清掉 B 的处理状态
    await wrapper.get('[data-testid="raw-text-input"]').setValue('文本B')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()
    expect(store.processing).toBe(true)
    const taskB = store.currentTaskId

    pendingA.resolve(makeTextResult({ text: '文本A', mode: 'fast' }, '结果A'))
    await flushPromises()

    expect(store.processing).toBe(true)
    expect(store.currentTaskId).toBe(taskB)
    expect(store.displayedText).toBe('')
    expect(wrapper.get('[data-testid="result-output"]').text()).not.toContain('结果A')

    pendingB.resolve(makeTextResult({ text: '文本B', mode: 'fast' }, '结果B'))
    await flushPromises()

    expect(store.displayedText).toBe('结果B')
    await wrapper.get('[data-testid="copy-result-btn"]').trigger('click')
    expect(writeText).toHaveBeenCalledWith('结果B')
  })

  it('取消后迟到结果被忽略，清空重输相同字串再提交成功', async () => {
    const writeText = installClipboardMock()
    const pendingFirst = createDeferred<ProcessTextResult>()
    const processText = vi
      .fn()
      .mockImplementationOnce(() => pendingFirst.promise)
      .mockImplementationOnce(async (req: ProcessTextRequest) =>
        makeTextResult(req, '重提结果')
      )
      .mockImplementationOnce(async (req: ProcessTextRequest) =>
        makeTextResult(req, '文本B结果')
      )
    const cancel = vi.fn(async () => true)
    const bridge = createMockRewriteBridge({ processText, cancel })
    setRewriteBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const store = useRewriteStore(pinia)
    const wrapper = mount(TextPage, {
      global: {
        plugins: [pinia, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    await wrapper.get('[data-testid="raw-text-input"]').setValue('相同文本')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="cancel-process-btn"]').trigger('click')
    await flushPromises()

    pendingFirst.resolve(makeTextResult({ text: '相同文本', mode: 'fast' }, '迟到结果'))
    await flushPromises()
    expect(store.result).toBeNull()
    expect(store.displayedText).toBe('')
    expect(wrapper.get('[data-testid="result-output"]').text()).not.toContain('迟到结果')

    await wrapper.get('[data-testid="clear-input-btn"]').trigger('click')
    expect(store.rawText).toBe('')
    // 重输与被取消任务完全相同的字串：新版本提交应正常生效
    await wrapper.get('[data-testid="raw-text-input"]').setValue('相同文本')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()
    expect(store.displayedText).toBe('重提结果')
    await wrapper.get('[data-testid="copy-result-btn"]').trigger('click')
    expect(writeText).toHaveBeenCalledWith('重提结果')

    // 再编辑并提交 B 同样成功，且复制读取 B 的当前结果
    await wrapper.get('[data-testid="raw-text-input"]').setValue('文本B')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()
    expect(store.displayedText).toBe('文本B结果')
    await wrapper.get('[data-testid="copy-result-btn"]').trigger('click')
    expect(writeText).toHaveBeenCalledWith('文本B结果')
  })

  it('B10 模式紧凑单选：仅当前模式一行说明，方向键/Home/End 可切换', async () => {
    const wrapper = mount(ModeSelector, {
      props: {
        modelValue: 'fast',
        llmAvailable: false
      },
      global: {
        plugins: [createDesktopI18n('zh-CN')]
      }
    })

    // 紧凑：各选项只保留名称与徽标，不再逐项堆完整描述
    expect(wrapper.get('[data-testid="mode-option-fast"]').text()).toContain('默认')
    expect(wrapper.get('[data-testid="mode-option-fast"]').text()).not.toContain('确定性规范化')
    expect(wrapper.get('[data-testid="mode-option-smart"]').text()).toContain('需要本地文本模型')
    expect(wrapper.get('[data-testid="mode-option-smart"]').text()).not.toContain('安全回退')

    // 当前模式说明一行
    const descriptions = wrapper.findAll('[data-testid="mode-description"]')
    expect(descriptions).toHaveLength(1)
    expect(descriptions[0].text()).toContain('用本地规则处理口头语和标点')

    // 键盘单选：选中项可 Tab，其余 roving tabindex=-1；方向键切换并移动焦点
    expect(wrapper.get('[data-testid="mode-option-fast"]').attributes('tabindex')).toBe('0')
    expect(wrapper.get('[data-testid="mode-option-smart"]').attributes('tabindex')).toBe('-1')
    await wrapper.get('[data-testid="mode-option-fast"]').trigger('keydown', { key: 'ArrowRight' })
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual(['smart'])
    await wrapper.get('[data-testid="mode-option-smart"]').trigger('keydown', { key: 'ArrowLeft' })
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual(['fast'])
    await wrapper.get('[data-testid="mode-option-rewrite"]').trigger('keydown', { key: 'Home' })
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual(['raw'])
    await wrapper.get('[data-testid="mode-option-raw"]').trigger('keydown', { key: 'End' })
    expect(wrapper.emitted('update:modelValue')?.at(-1)).toEqual(['rewrite'])
  })

  it('R3 先选择处理模式，再对照原文和结果；按需展示专业选项', async () => {
    const processText = vi
      .fn()
      .mockImplementationOnce(async (req: ProcessTextRequest): Promise<ProcessTextResult> => ({
        taskId: req.taskId ?? 'task-fb2',
        requestedMode: 'smart',
        actualMode: 'fast',
        rawText: req.text,
        normalizedText: '回退结果。',
        selectedText: '回退结果。',
        warnings: ['本地 LLM 模型不可用，已安全回退'],
        fallbackReason: '本地 LLM 模型不可用，已安全回退',
        llmInvoked: true,
        durationMs: 20
      }))
      .mockImplementationOnce(async (req: ProcessTextRequest): Promise<ProcessTextResult> => ({
        ...makeTextResult(req, '润色结果。'),
        llmInvoked: true
      }))
    const bridge = createMockRewriteBridge({ processText })
    setRewriteBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const wrapper = mount(TextPage, {
      global: {
        plugins: [pinia, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    // 输入在模式选择之前（先放正文）
    const rawEl = wrapper.get('[data-testid="raw-text-input"]').element
    const modeEl = wrapper.get('[data-testid="mode-option-fast"]').element
    expect(modeEl.compareDocumentPosition(rawEl) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()

    // 默认：不展示风格与保护词；Smart 展示保护词；Rewrite 两者都展示
    expect(wrapper.find('[data-testid="protected-terms-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="rewrite-style-select"]').exists()).toBe(false)
    await wrapper.get('[data-testid="mode-option-smart"]').trigger('click')
    expect(wrapper.find('[data-testid="protected-terms-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="rewrite-style-select"]').exists()).toBe(false)
    await wrapper.get('[data-testid="mode-option-rewrite"]').trigger('click')
    expect(wrapper.find('[data-testid="protected-terms-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="rewrite-style-select"]').exists()).toBe(true)

    // 回退结果：标题直接标“已回退到快速纠错”，原因可展开查看
    await wrapper.get('[data-testid="mode-option-smart"]').trigger('click')
    await wrapper.get('[data-testid="raw-text-input"]').setValue('原文一')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="result-outcome"]').text()).toContain('本次改用快速纠错')
    const fallbackEl = wrapper.get('[data-testid="fallback-banner"]').element
    expect(fallbackEl.tagName).toBe('DETAILS')
    expect(fallbackEl.textContent).toContain('本地 LLM 模型不可用，已安全回退')

    // 成功润色：标题直接标“已润色”，原文仍可随时取回
    await wrapper.get('[data-testid="raw-text-input"]').setValue('原文二')
    await wrapper.get('[data-testid="mode-option-rewrite"]').trigger('click')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="result-outcome"]').text()).toContain('已润色')
    await wrapper.get('[data-testid="view-raw-btn"]').trigger('click')
    expect(wrapper.get('[data-testid="result-output"]').text()).toContain('原文二')
  })

  it('C 英文模式说明与结果标题可用，复制失败提示下一步', async () => {
    const writeText = vi.fn(async () => {
      throw new Error('denied')
    })
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText },
      configurable: true
    })
    const bridge = createMockRewriteBridge()
    setRewriteBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const wrapper = mount(TextPage, {
      global: {
        plugins: [pinia, createDesktopI18n('en')]
      }
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="mode-description"]').text()).toContain(
      'Local rules for punctuation and filler words'
    )

    await wrapper.get('[data-testid="raw-text-input"]').setValue('some raw text')
    await wrapper.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="result-output"]').text()).toContain('我们今天先把 Redis 连接池修一下。')
    expect(wrapper.get('[data-testid="result-outcome"]').text()).toContain('Corrected')

    await wrapper.get('[data-testid="copy-result-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('denied')
    expect(wrapper.text()).toContain('copy manually')
  })

  it('同一正文切换参数或重新提交失败时不能复制上次结果', async () => {
    setActivePinia(createPinia())
    const bridge = createMockRewriteBridge()
    setRewriteBridge(bridge)
    const store = useRewriteStore()
    store.rawText = 'A'
    await store.processText()
    expect(store.displayedText).not.toBe('')
    store.setMode('rewrite')
    expect(store.displayedText).toBe('')
    await store.processText()
    store.style = 'formal'
    expect(store.displayedText).toBe('')
    await store.processText()
    store.protectedTermsInput = 'A'
    expect(store.displayedText).toBe('')
    await store.processText()
    vi.mocked(bridge.processText).mockRejectedValueOnce(new Error('offline'))
    await store.processText()
    expect(store.error?.message).toBe('offline')
    expect(store.displayedText).toBe('')
  })

  it('剪贴板接口缺失时提供手动复制提示，编辑后清除提示', async () => {
    Object.defineProperty(navigator, 'clipboard', { value: undefined, configurable: true })
    setRewriteBridge(createMockRewriteBridge())
    const pinia = createPinia()
    setActivePinia(pinia)
    const wrapper = mount(TextPage, { global: { plugins: [pinia, createDesktopI18n('zh-CN')] } })
    const store = useRewriteStore()
    store.rawText = 'A'
    await store.processText()
    await flushPromises()
    await wrapper.get('[data-testid="copy-result-btn"]').trigger('click')
    expect(wrapper.text()).toContain('手动选中')
    expect(wrapper.text()).not.toContain('已复制')
    store.rawText = 'B'
    await flushPromises()
    expect(wrapper.text()).not.toContain('手动选中')
  })

  it('ModeSelector 支持独立复用与受控切换', async () => {
    const wrapper = mount(ModeSelector, {
      props: {
        modelValue: 'fast',
        llmAvailable: true
      },
      global: {
        plugins: [createDesktopI18n('zh-CN')]
      }
    })

    await wrapper.get('[data-testid="mode-option-rewrite"]').trigger('click')
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual(['rewrite'])
  })

  it('D03 文本处理页保护拦截使用低干扰提示且不显示内部英文拒绝串（中英）', async () => {
    const negRejected =
      'rewriter output rejected: the rewrite changed the number of the negation "不" from 1 to 0'
    const bridge = createMockRewriteBridge({
      processText: vi.fn(async (req): Promise<ProcessTextResult> => ({
        taskId: req.taskId ?? 'task-prot',
        requestedMode: 'smart',
        actualMode: 'raw',
        rawText: req.text,
        normalizedText: req.text,
        selectedText: req.text,
        warnings: [negRejected],
        fallbackReason: negRejected,
        llmInvoked: true,
        durationMs: 20
      }))
    })
    setRewriteBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const wrapperZh = mount(TextPage, {
      global: { plugins: [pinia, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    await wrapperZh.get('[data-testid="mode-option-smart"]').trigger('click')
    await wrapperZh.get('[data-testid="raw-text-input"]').setValue('我不想去')
    await wrapperZh.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()

    const bannerZh = wrapperZh.get('[data-testid="fallback-banner"]')
    expect(bannerZh.attributes('data-fallback-kind')).toBe('protection')
    expect(bannerZh.attributes('role')).toBe('status')
    expect(bannerZh.text()).toContain('保留原文')
    expect(bannerZh.text()).not.toContain('rewriter output rejected')
    expect(bannerZh.text()).not.toContain('the rewrite changed')
    // fallbackReason 与 warnings 相同时去重，不重复渲染 <p>
    expect(bannerZh.findAll('p')).toHaveLength(0)
    wrapperZh.unmount()

    const piniaEn = createPinia()
    setActivePinia(piniaEn)
    const wrapperEn = mount(TextPage, {
      global: { plugins: [piniaEn, createDesktopI18n('en')] }
    })
    await flushPromises()
    await wrapperEn.get('[data-testid="mode-option-smart"]').trigger('click')
    await wrapperEn.get('[data-testid="raw-text-input"]').setValue('I do not want to go')
    await wrapperEn.get('[data-testid="process-text-btn"]').trigger('click')
    await flushPromises()

    const bannerEn = wrapperEn.get('[data-testid="fallback-banner"]')
    expect(bannerEn.attributes('data-fallback-kind')).toBe('protection')
    expect(bannerEn.text()).toContain('Original kept')
    expect(bannerEn.text()).not.toContain('rewriter output rejected')
    wrapperEn.unmount()
  })
})
