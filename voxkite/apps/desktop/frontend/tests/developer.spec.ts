import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, shallowMount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import DeveloperPage from '@/pages/DeveloperPage.vue'
import AppShell from '@/components/AppShell.vue'
import SidebarNav from '@/components/SidebarNav.vue'
import PageHeader from '@/components/PageHeader.vue'
import { routes } from '@/router'
import { createDesktopI18n } from '@/locales'
import { setDeveloperBridge, type DeveloperBridge } from '@/services/developer'
import { setRuntimeBridge, type RuntimeBridge } from '@/services/runtime'
import { setDictationBridge, type DictationBridge } from '@/services/dictation'
import { setPreferenceBridge, type PreferenceBridge } from '@/services/preferences'
import { createEmptySnapshot, useRuntimeStore } from '@/stores/runtime'
import type {
  DiagnosticsReport,
  EmbeddingEncodeResult,
  EndpointInfo,
  TokenSummary
} from '@/types/developer'

function createMockRuntimeBridge(): RuntimeBridge {
  const snap = createEmptySnapshot()
  snap.connState = 'connected'
  snap.ownership = 'managed'
  snap.endpoint = 'http://127.0.0.1:51234'
  snap.models = [
    {
      id: 'qwen3-embedding-0.6b-q8_0',
      version: '1.0.0',
      provider: 'llamacpp',
      task: 'embedding',
      verification: 'unverified',
      capabilities: ['embedding'],
      state: 'loaded',
      refCount: 0
    }
  ]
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

function createMockDeveloperBridge(overrides?: Partial<DeveloperBridge>): DeveloperBridge {
  const ep: EndpointInfo = {
    endpoint: 'http://127.0.0.1:51234',
    connState: 'connected',
    ownership: 'managed',
    externalAccess: false,
    loopbackOnly: true,
    accessMode: 'desktop_internal',
    accessSummary: '仅桌面内部连接（随机空闲 loopback 端口与私有凭据，外部开发端口未开放）'
  }
  const tok: TokenSummary = {
    available: true,
    inferenceMasked: 'vk_••••••••abcd',
    adminMasked: 'vk_••••••••wxyz',
    tokenFileLabel: '桌面私有凭据 (0600)',
    canRotate: true,
    notice: 'Token 仅在内存中脱敏展示'
  }
  const diag: DiagnosticsReport = {
    generatedAt: '2026-12-13T00:00:00Z',
    appVersion: '2.0.0-desktop',
    os: 'darwin',
    arch: 'amd64',
    serviceVersion: '0.9.0',
    connState: 'connected',
    ownership: 'managed',
    externalAccess: false,
    endpointSanitized: 'http://127.0.0.1:51234',
    healthy: true,
    ready: true,
    capabilities: createEmptySnapshot().capabilities,
    models: [],
    resources: createEmptySnapshot().resources,
    redactionPolicy: '已自动脱敏：不包含 API Token、原始音频 PCM、转写/输入正文'
  }

  return {
    getEndpointInfo: vi.fn(async () => ep),
    setExternalAccess: vi.fn(async (enabled: boolean) => ({
      ...ep,
      externalAccess: enabled,
      endpoint: enabled ? 'http://127.0.0.1:9981' : 'http://127.0.0.1:51234',
      preferredPort: enabled ? 9981 : 51234,
      actualPort: enabled ? 9981 : 51234,
      accessMode: enabled ? 'loopback_external' : 'desktop_internal',
      accessSummary: enabled ? '已开启本机 loopback 外部开发端口' : ep.accessSummary
    })),
    setServicePort: vi.fn(async (port: number) => {
      const effective = port === 0 ? 9981 : port
      const nextEp: EndpointInfo = {
        ...ep,
        endpoint: `http://127.0.0.1:${effective}`,
        preferredPort: effective,
        actualPort: effective
      }
      return {
        endpoint: nextEp,
        configuredPort: port,
        preferredPort: effective,
        actualPort: effective
      }
    }),
    getTokenSummary: vi.fn(async () => tok),
    rotateTokens: vi.fn(async () => ({
      ...tok,
      inferenceMasked: 'vk_••••••••9999',
      notice: '凭据已轮换并重启受管服务生效'
    })),
    copyToken: vi.fn(async (scope) =>
      scope === 'inference' ? 'raw-inf-secret-token' : 'raw-adm-secret-token'
    ),
    encodeEmbedding: vi.fn(async (req): Promise<EmbeddingEncodeResult> => ({
      resolvedModel: req.model,
      version: '1.0.0',
      vectorSpaceId: `vxs1:${req.profile}`,
      profile: req.profile,
      dimensions: 4,
      vectors: req.input.map((_, idx) => ({
        inputIndex: idx,
        dimensions: 4,
        vectorPreview: [0.6, 0.8, 0, 0],
        vector: [0.6, 0.8, 0, 0],
        norm: 1
      }))
    })),
    computeCosineSimilarity: vi.fn(async (_a, _b, spaceA, spaceB) => {
      if (spaceA !== spaceB) {
        throw {
          code: 'VECTOR_SPACE_MISMATCH',
          message: '向量空间标识（VectorSpaceID）不一致，禁止跨空间计算相似度',
          retryable: false
        }
      }
      return { similarity: 0.96, vectorSpaceId: spaceA, dimensions: 4 }
    }),
    buildDiagnosticsPreview: vi.fn(async () => diag),
    exportRedactedDiagnostics: vi.fn(async (outPath: string) => `/tmp/${outPath}`),
    ...overrides
  }
}

function installShellBridges() {
  setDictationBridge({
    onDictationState: vi.fn(() => () => {}),
    getConfig: vi.fn(async () => undefined),
    copyLastResult: vi.fn(async () => '')
  } as unknown as DictationBridge)
  setPreferenceBridge({
    getPreferences: vi.fn(async () => undefined)
  } as unknown as PreferenceBridge)
}

async function mountDeveloperPage(
  devBridge: DeveloperBridge,
  locale: 'zh-CN' | 'en' = 'zh-CN',
  attachTo?: HTMLElement
) {
  setDeveloperBridge(devBridge)
  const pinia = createPinia()
  setActivePinia(pinia)
  const runtimeStore = useRuntimeStore()
  runtimeStore.applySnapshot(await createMockRuntimeBridge().snapshot())
  const wrapper = mount(DeveloperPage, {
    attachTo,
    global: { plugins: [pinia, createDesktopI18n(locale)] }
  })
  await flushPromises()
  return { wrapper, pinia, runtimeStore }
}

describe('Voxkite Desktop V2 UI08/UI08b DeveloperPage (D08)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    setRuntimeBridge(createMockRuntimeBridge())
    localStorage.clear()
    sessionStorage.clear()
  })

  it('Token 脱敏展示、不写入前端持久化存储，并支持切换外部入口与轮换', async () => {
    const devBridge = createMockDeveloperBridge()
    setDeveloperBridge(devBridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const runtimeStore = useRuntimeStore()
    runtimeStore.applySnapshot(await createMockRuntimeBridge().snapshot())

    const writeTextMock = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: writeTextMock },
      configurable: true
    })

    const wrapper = mount(DeveloperPage, {
      global: { plugins: [pinia, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    // 脱敏掩码展示，绝不泄露明文 Token
    expect(wrapper.get('[data-testid="inference-token-masked"]').text()).toBe('vk_••••••••abcd')
    expect(wrapper.get('[data-testid="admin-token-masked"]').text()).toBe('vk_••••••••wxyz')
    expect(wrapper.html()).not.toContain('raw-inf-secret-token')
    expect(wrapper.html()).not.toContain('raw-adm-secret-token')

    // 显式复制 Token 写入剪贴板，但 localStorage/sessionStorage 保持为空
    await wrapper.get('[data-testid="copy-inference-token-btn"]').trigger('click')
    await flushPromises()
    expect(devBridge.copyToken).toHaveBeenCalledWith('inference')
    expect(writeTextMock).toHaveBeenCalledWith('raw-inf-secret-token')
    expect(localStorage.length).toBe(0)
    expect(sessionStorage.length).toBe(0)

    // 切换开启外部入口
    await wrapper.get('[data-testid="external-access-toggle"]').trigger('click')
    await flushPromises()
    expect(devBridge.setExternalAccess).toHaveBeenCalledWith(true)
    expect(wrapper.get('[data-testid="endpoint-display"]').text()).toContain('http://127.0.0.1:9981')

    // 轮换凭据需二次确认
    await wrapper.get('[data-testid="rotate-tokens-btn"]').trigger('click')
    await wrapper.get('[data-testid="confirm-rotate-btn"]').trigger('click')
    await flushPromises()
    expect(devBridge.rotateTokens).toHaveBeenCalled()
    expect(wrapper.get('[data-testid="inference-token-masked"]').text()).toBe('vk_••••••••9999')
  })

  it('Tab 切换、多语言 API 样例、Embedding 跨空间拒绝提示与诊断预览导出', async () => {
    const devBridge = createMockDeveloperBridge()
    setDeveloperBridge(devBridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const runtimeStore = useRuntimeStore()
    runtimeStore.applySnapshot(await createMockRuntimeBridge().snapshot())

    const wrapper = mount(DeveloperPage, {
      global: { plugins: [pinia, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    // 1. 切换到 API 测试 Tab，检查真实端点与占位 Token
    await wrapper.get('[data-testid="dev-tab-api"]').trigger('click')
    expect(wrapper.get('[data-testid="api-snippet-code"]').text()).toContain('http://127.0.0.1:51234')
    expect(wrapper.get('[data-testid="api-snippet-code"]').text()).toContain('<YOUR_INFERENCE_TOKEN>')
    await wrapper.get('[data-testid="snippet-lang-python"]').trigger('click')
    expect(wrapper.get('[data-testid="api-snippet-code"]').text()).toContain('import requests')

    // 2. 切换到 Embedding Tab，默认 query=retrieval-query-v1 与 candidate=retrieval-document-v1 触发跨空间拒绝
    await wrapper.get('[data-testid="dev-tab-embedding"]').trigger('click')
    await wrapper.get('[data-testid="run-embedding-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="query-space-id"]').text()).toBe('vxs1:retrieval-query-v1')
    expect(wrapper.get('[data-testid="similarity-error"]').text()).toContain('VECTOR_SPACE_MISMATCH')

    // 3. 切换到相同空间（如同为 raw-v1）后成功计算相似度
    await wrapper.get('[data-testid="embedding-query-profile"]').setValue('raw-v1')
    await wrapper.get('[data-testid="embedding-candidate-profile"]').setValue('raw-v1')
    await wrapper.get('[data-testid="run-embedding-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="similarity-error"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="similarity-row"]').length).toBeGreaterThan(0)
    expect(wrapper.findAll('[data-testid="similarity-row"]')[0].text()).toContain('0.9600')

    // 4. 切换到诊断 Tab，验证脱敏预览与导出
    await wrapper.get('[data-testid="dev-tab-diagnostics"]').trigger('click')
    await flushPromises()
    expect(devBridge.buildDiagnosticsPreview).toHaveBeenCalled()
    expect(wrapper.get('[data-testid="diagnostics-preview"]').text()).toContain('endpointSanitized')
    expect(wrapper.get('[data-testid="diagnostics-preview"]').text()).not.toContain('raw-inf-secret-token')

    await wrapper.get('[data-testid="export-diagnostics-btn"]').trigger('click')
    await flushPromises()
    expect(devBridge.exportRedactedDiagnostics).toHaveBeenCalled()
    expect(wrapper.get('[data-testid="diagnostics-exported-notice"]').text()).toContain(
      '/tmp/voxkite-diagnostics-redacted.json'
    )
  })

  it('展示全部 6 张 API 样例（含 LLM 改写与 Zipformer 流式识别）及端口顺延与自定义配置', async () => {
    const devBridge = createMockDeveloperBridge({
      getEndpointInfo: vi.fn(async () => ({
        endpoint: 'http://127.0.0.1:9982',
        connState: 'connected',
        ownership: 'managed',
        externalAccess: false,
        loopbackOnly: true,
        preferredPort: 9981,
        actualPort: 9982,
        portFallbackNotice: '默认端口 9981 已被其他程序占用，已自动切换至 9982',
        accessMode: 'desktop_internal',
        accessSummary: '仅桌面内部连接'
      }))
    })
    setDeveloperBridge(devBridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const runtimeStore = useRuntimeStore()
    runtimeStore.applySnapshot(await createMockRuntimeBridge().snapshot())

    const wrapper = mount(DeveloperPage, {
      global: { plugins: [pinia, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    // 1. 端口顺延提示与当前真实端口展示
    expect(wrapper.get('[data-testid="port-fallback-notice"]').text()).toContain(
      '默认端口 9981 已被其他程序占用，已自动切换至 9982'
    )
    expect(wrapper.get('[data-testid="actual-port-display"]').text()).toContain('9982')

    // 2. 自定义端口校验与保存、恢复默认 9981
    await wrapper.get('[data-testid="service-port-input"]').setValue('80')
    await wrapper.get('[data-testid="save-service-port-btn"]').trigger('click')
    expect(wrapper.get('[data-testid="port-validation-error"]').text()).toContain('1024')
    expect(devBridge.setServicePort).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="service-port-input"]').setValue('19981')
    await wrapper.get('[data-testid="save-service-port-btn"]').trigger('click')
    await flushPromises()
    expect(devBridge.setServicePort).toHaveBeenCalledWith(19981)
    expect(wrapper.get('[data-testid="endpoint-display"]').text()).toContain('http://127.0.0.1:19981')

    await wrapper.get('[data-testid="reset-service-port-btn"]').trigger('click')
    await flushPromises()
    expect(devBridge.setServicePort).toHaveBeenCalledWith(0)

    // 3. API 测试页签展示全部 8 张样例卡片，验证 /v1/text/rewrite、/v1/chat/completions、/v1/responses 与 WS /v1/realtime
    await wrapper.get('[data-testid="dev-tab-api"]').trigger('click')
    const endpointKeys = [
      'transcriptions',
      'speech',
      'normalize',
      'rewrite',
      'chat_completions',
      'responses',
      'realtime',
      'embedding'
    ]
    for (const key of endpointKeys) {
      expect(wrapper.find(`[data-testid="api-endpoint-${key}"]`).exists()).toBe(true)
    }

    await wrapper.get('[data-testid="api-endpoint-rewrite"]').trigger('click')
    const rewriteDocPanel = wrapper.get('[data-testid="api-doc-panel"]')
    expect(rewriteDocPanel.get('[data-testid="api-doc-method"]').text()).toBe('POST')
    expect(rewriteDocPanel.get('[data-testid="api-doc-url"]').text()).toBe(
      'http://127.0.0.1:9981/v1/text/rewrite'
    )
    expect(rewriteDocPanel.get('[data-testid="api-doc-scope"]').text()).toContain('inference')
    expect(rewriteDocPanel.get('[data-testid="api-doc-model"]').text()).toContain('qwen3-0.6b-q4-k-m')
    expect(rewriteDocPanel.text()).toContain('/v1/chat/completions')
    expect(rewriteDocPanel.text()).toContain('/v1/responses')
    expect(rewriteDocPanel.get('[data-testid="api-doc-params"]').text()).toContain('mode')
    expect(rewriteDocPanel.get('[data-testid="api-doc-params"]').text()).toContain('style')
    expect(rewriteDocPanel.get('[data-testid="api-doc-response"]').text()).toContain('rewritten_text')
    expect(rewriteDocPanel.html()).not.toContain('raw-inf-secret-token')
    expect(rewriteDocPanel.html()).not.toContain('raw-adm-secret-token')

    for (const lang of ['curl', 'go', 'python', 'javascript'] as const) {
      await wrapper.get(`[data-testid="snippet-lang-${lang}"]`).trigger('click')
      const code = wrapper.get('[data-testid="api-snippet-code"]').text()
      expect(code).toContain('/v1/text/rewrite')
      expect(code).toContain('protected_terms')
      expect(code).toContain('<YOUR_INFERENCE_TOKEN>')
    }

    // 验证通用 OpenAI 兼容对话接口 /v1/chat/completions
    await wrapper.get('[data-testid="api-endpoint-chat_completions"]').trigger('click')
    const chatDocPanel = wrapper.get('[data-testid="api-doc-panel"]')
    expect(chatDocPanel.get('[data-testid="api-doc-method"]').text()).toBe('POST')
    expect(chatDocPanel.get('[data-testid="api-doc-url"]').text()).toBe(
      'http://127.0.0.1:9981/v1/chat/completions'
    )
    expect(chatDocPanel.get('[data-testid="api-doc-scope"]').text()).toContain('inference')
    expect(chatDocPanel.get('[data-testid="api-doc-model"]').text()).toContain('qwen3-0.6b-q4-k-m')
    expect(chatDocPanel.text()).toContain('/openai/v1/chat/completions')
    expect(chatDocPanel.get('[data-testid="api-doc-params"]').text()).toContain('messages')
    expect(chatDocPanel.get('[data-testid="api-doc-params"]').text()).toContain('stream')
    expect(chatDocPanel.get('[data-testid="api-doc-response"]').text()).toContain('chat.completion')
    expect(chatDocPanel.html()).not.toContain('raw-inf-secret-token')
    expect(chatDocPanel.html()).not.toContain('raw-adm-secret-token')

    for (const lang of ['curl', 'go', 'python', 'javascript'] as const) {
      await wrapper.get(`[data-testid="snippet-lang-${lang}"]`).trigger('click')
      const code = wrapper.get('[data-testid="api-snippet-code"]').text()
      expect(code).toContain('http://127.0.0.1:9981/v1/chat/completions')
      expect(code).toContain('qwen3-0.6b-q4-k-m')
      expect(code).toContain('<YOUR_INFERENCE_TOKEN>')
      expect(code).not.toContain('raw-inf-secret-token')
      expect(code).not.toContain('raw-adm-secret-token')
      if (lang === 'python' || lang === 'javascript') {
        expect(code).toContain('OpenAI')
      }
    }

    // 验证新版 OpenAI Responses API /v1/responses
    await wrapper.get('[data-testid="api-endpoint-responses"]').trigger('click')
    const responsesDocPanel = wrapper.get('[data-testid="api-doc-panel"]')
    expect(responsesDocPanel.get('[data-testid="api-doc-method"]').text()).toBe('POST')
    expect(responsesDocPanel.get('[data-testid="api-doc-url"]').text()).toBe(
      'http://127.0.0.1:9981/v1/responses'
    )
    expect(responsesDocPanel.get('[data-testid="api-doc-scope"]').text()).toContain('inference')
    expect(responsesDocPanel.get('[data-testid="api-doc-model"]').text()).toContain('qwen3-0.6b-q4-k-m')
    expect(responsesDocPanel.text()).toContain('/openai/v1/responses')
    expect(responsesDocPanel.get('[data-testid="api-doc-params"]').text()).toContain('instructions')
    expect(responsesDocPanel.get('[data-testid="api-doc-params"]').text()).toContain('max_output_tokens')
    expect(responsesDocPanel.get('[data-testid="api-doc-response"]').text()).toContain('output_text')
    expect(responsesDocPanel.html()).not.toContain('raw-inf-secret-token')
    expect(responsesDocPanel.html()).not.toContain('raw-adm-secret-token')

    for (const lang of ['curl', 'go', 'python', 'javascript'] as const) {
      await wrapper.get(`[data-testid="snippet-lang-${lang}"]`).trigger('click')
      const code = wrapper.get('[data-testid="api-snippet-code"]').text()
      expect(code).toContain('http://127.0.0.1:9981/v1/responses')
      expect(code).toContain('qwen3-0.6b-q4-k-m')
      expect(code).toContain('<YOUR_INFERENCE_TOKEN>')
      expect(code).not.toContain('raw-inf-secret-token')
      expect(code).not.toContain('raw-adm-secret-token')
      if (lang === 'python' || lang === 'javascript') {
        expect(code).toContain('OpenAI')
      }
    }

    await wrapper.get('[data-testid="api-endpoint-realtime"]').trigger('click')
    const realtimeDocPanel = wrapper.get('[data-testid="api-doc-panel"]')
    expect(realtimeDocPanel.get('[data-testid="api-doc-method"]').text()).toBe('WS')
    expect(realtimeDocPanel.get('[data-testid="api-doc-url"]').text()).toBe(
      'ws://127.0.0.1:9981/v1/realtime'
    )
    expect(realtimeDocPanel.get('[data-testid="api-doc-model"]').text()).toContain(
      'zipformer-streaming-zh-en'
    )
    expect(realtimeDocPanel.text()).toContain('/v1/realtime/tickets')
    expect(realtimeDocPanel.text()).toContain('embedded')
    expect(realtimeDocPanel.get('[data-testid="api-doc-params"]').text()).toContain('payload.model')
    expect(realtimeDocPanel.get('[data-testid="api-doc-response"]').text()).toContain('transcript.final')

    for (const lang of ['curl', 'go', 'python', 'javascript'] as const) {
      await wrapper.get(`[data-testid="snippet-lang-${lang}"]`).trigger('click')
      const code = wrapper.get('[data-testid="api-snippet-code"]').text()
      expect(code).toContain('/v1/realtime/tickets')
      expect(code).toContain('/v1/realtime')
      expect(code).toContain('zipformer-streaming-zh-en')
      expect(code).toContain('embedded')
      expect(code).toContain('<YOUR_INFERENCE_TOKEN>')
    }

    // 4. 验证其余端点（transcriptions / speech / normalize / embedding）契约面板渲染
    await wrapper.get('[data-testid="api-endpoint-transcriptions"]').trigger('click')
    expect(wrapper.get('[data-testid="api-doc-url"]').text()).toBe(
      'http://127.0.0.1:9981/v1/audio/transcriptions'
    )
    expect(wrapper.get('[data-testid="api-doc-params"]').text()).toContain('response_format')

    await wrapper.get('[data-testid="api-endpoint-speech"]').trigger('click')
    expect(wrapper.get('[data-testid="api-doc-url"]').text()).toBe('http://127.0.0.1:9981/v1/audio/speech')
    expect(wrapper.get('[data-testid="api-doc-response"]').text()).toContain('audio/wav')

    await wrapper.get('[data-testid="api-endpoint-normalize"]').trigger('click')
    expect(wrapper.get('[data-testid="api-doc-url"]').text()).toBe(
      'http://127.0.0.1:9981/v1/text/normalize'
    )
    expect(wrapper.get('[data-testid="api-doc-response"]').text()).toContain('normalized_text')

    await wrapper.get('[data-testid="api-endpoint-embedding"]').trigger('click')
    expect(wrapper.get('[data-testid="api-doc-url"]').text()).toBe(
      'http://127.0.0.1:9981/v1/embedding/encode'
    )
    expect(wrapper.get('[data-testid="api-doc-response"]').text()).toContain('vector_space_id')
    expect(wrapper.html()).not.toContain('raw-inf-secret-token')
    expect(wrapper.html()).not.toContain('raw-adm-secret-token')
  })

  it('D08 B11 普通页脚不常驻端口/Daemon/托管，侧栏单一服务入口保留简短健康状态并打开已有详情', async () => {
    installShellBridges()
    setRuntimeBridge(createMockRuntimeBridge())
    const pinia = createPinia()
    setActivePinia(pinia)
    const runtimeStore = useRuntimeStore()
    runtimeStore.applySnapshot(await createMockRuntimeBridge().snapshot())
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/')
    await router.isReady()

    const shell = shallowMount(AppShell, {
      global: {
        plugins: [pinia, router, createDesktopI18n('zh-CN')],
        stubs: { SidebarNav: true, ServiceControlDialog: true, OnboardingWizard: true }
      }
    })
    await flushPromises()
    // No footer when there is no retained result. Help and language now live in the titlebar.
    expect(shell.find('footer').exists()).toBe(false)
    expect(shell.html()).not.toContain('51234')
    expect(shell.html()).not.toContain('127.0.0.1')
    const header = mount(PageHeader, {
      props: { title: '开发者中心' },
      global: { plugins: [pinia, createDesktopI18n('zh-CN')] }
    })
    expect(header.find('[data-testid="open-onboarding-btn"]').exists()).toBe(true)
    expect(header.find('[aria-label*="Switch Language"]').exists()).toBe(true)

    const nav = mount(SidebarNav, {
      global: { plugins: [pinia, router, createDesktopI18n('zh-CN')] }
    })
    expect(nav.text()).toContain('语音转写')
    expect(nav.text()).toContain('语音输入')
    expect(nav.text()).not.toContain('结果留在这里')
    expect(nav.text()).not.toContain('输入到其他应用的光标处')
    const labels = nav.findAll('button').map((b) => b.text())
    expect(
      labels.filter((t) =>
        ['首页', '语音转写', '语音朗读', '文本处理', '语音输入', '模型管理', '设置', '开发者中心'].some(
          (k) => t.includes(k)
        )
      )
    ).toHaveLength(8)

    const serviceBtn = nav.get('[data-testid="sidebar-service-btn"]')
    expect(serviceBtn.text()).toContain('本地服务已连接')
    expect(serviceBtn.text()).not.toContain('托管')
    expect(serviceBtn.text()).not.toContain('51234')
    expect(serviceBtn.text()).not.toContain('127.0.0.1')
    await serviceBtn.trigger('click')
    expect(runtimeStore.serviceDialogOpen).toBe(true)
  })

  it('D08 B11 连接面板地址/状态/可运行示例与显式复制同区，示例联动真实地址且不含明文 Token，复制失败可恢复', async () => {
    const devBridge = createMockDeveloperBridge()
    const writeTextMock = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: writeTextMock },
      configurable: true
    })
    const { wrapper } = await mountDeveloperPage(devBridge)

    const panel = wrapper.get('[data-testid="developer-connect-panel"]')
    expect(panel.get('[data-testid="endpoint-display"]').text()).toContain('http://127.0.0.1:51234')
    expect(panel.get('[data-testid="connection-status-display"]').text()).toContain('已连接')
    const example = panel.get('[data-testid="connect-example-code"]').text()
    expect(example).toContain('http://127.0.0.1:51234/v1/text/normalize')
    expect(example).toContain('VOXKITE_INFERENCE_TOKEN')
    expect(example).not.toContain('raw-inf-secret-token')
    expect(example).not.toContain('raw-adm-secret-token')
    expect(wrapper.html()).not.toContain('raw-inf-secret-token')

    await panel.get('[data-testid="copy-endpoint-btn"]').trigger('click')
    await flushPromises()
    expect(writeTextMock).toHaveBeenCalledWith('http://127.0.0.1:51234')
    expect(panel.get('[data-testid="copy-endpoint-btn"]').text()).toContain('已复制')

    writeTextMock.mockRejectedValueOnce(new Error('clipboard denied'))
    await panel.get('[data-testid="copy-connect-example-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="copy-error"]').text()).toContain('复制失败')
    // 错误可恢复：地址与示例仍可见，可再次显式复制且不涉及 Token 拉取
    expect(panel.get('[data-testid="endpoint-display"]').text()).toContain('51234')
    expect(devBridge.copyToken).not.toHaveBeenCalled()
    await panel.get('[data-testid="copy-endpoint-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="copy-error"]').exists()).toBe(false)
  })

  it('D08 B11/C 危险操作隔离在管理区，轮换确认默认聚焦取消、Esc/取消不调用且返回触发点', async () => {
    const devBridge = createMockDeveloperBridge()
    const host = document.createElement('div')
    document.body.appendChild(host)
    const { wrapper } = await mountDeveloperPage(devBridge, 'zh-CN', host)

    const management = wrapper.get('[data-testid="developer-management-panel"]')
    expect(management.find('[data-testid="service-port-input"]').exists()).toBe(true)
    expect(management.find('[data-testid="save-service-port-btn"]').exists()).toBe(true)
    expect(management.find('[data-testid="external-access-toggle"]').exists()).toBe(true)
    expect(management.find('[data-testid="rotate-tokens-btn"]').exists()).toBe(true)
    expect(management.find('[data-testid="open-service-management-btn"]').exists()).toBe(true)
    const connect = wrapper.get('[data-testid="developer-connect-panel"]')
    expect(connect.find('[data-testid="service-port-input"]').exists()).toBe(false)
    expect(connect.find('[data-testid="rotate-tokens-btn"]').exists()).toBe(false)

    const rotateBtn = wrapper.get('[data-testid="rotate-tokens-btn"]')
    ;(rotateBtn.element as HTMLElement).focus()
    await rotateBtn.trigger('click')
    await flushPromises()
    const dialog = wrapper.get('[data-testid="rotate-confirm-dialog"]')
    const cancelBtn = wrapper.get('[data-testid="cancel-rotate-btn"]')
    expect(document.activeElement).toBe(cancelBtn.element)

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(wrapper.find('[data-testid="rotate-confirm-dialog"]').exists()).toBe(false)
    expect(devBridge.rotateTokens).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(rotateBtn.element)

    await rotateBtn.trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="cancel-rotate-btn"]').trigger('click')
    await flushPromises()
    expect(devBridge.rotateTokens).not.toHaveBeenCalled()

    await rotateBtn.trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-rotate-btn"]').trigger('click')
    await flushPromises()
    expect(devBridge.rotateTokens).toHaveBeenCalledTimes(1)
    wrapper.unmount()
    host.remove()
  })

  it('D08 B11 外部所有权时管理区只读保护仍生效，英文管理区与连接面板文案双语', async () => {
    const devBridge = createMockDeveloperBridge({
      getEndpointInfo: vi.fn(async () => ({
        endpoint: 'http://127.0.0.1:18080',
        connState: 'connected' as const,
        ownership: 'external' as const,
        externalAccess: false,
        loopbackOnly: true,
        accessMode: 'external' as const,
        accessSummary: 'External standalone service (read-only)',
        readOnlyReason: 'External service is read-only in Desktop'
      })),
      getTokenSummary: vi.fn(async () => ({
        available: true,
        inferenceMasked: 'vk_••••••••abcd',
        adminMasked: 'vk_••••••••wxyz',
        tokenFileLabel: '0600',
        canRotate: false,
        notice: 'masked'
      }))
    })
    const { wrapper } = await mountDeveloperPage(devBridge, 'en')
    const management = wrapper.get('[data-testid="developer-management-panel"]')
    expect(wrapper.get('[role="tablist"]').attributes('aria-label')).toBe('Developer sections')
    expect(wrapper.html()).not.toMatch(/text-\[\d+px\]/)
    expect(management.text()).toContain('Management')
    expect(
      (management.get('[data-testid="service-port-input"]').element as HTMLInputElement).disabled
    ).toBe(true)
    expect(
      (management.get('[data-testid="save-service-port-btn"]').element as HTMLButtonElement).disabled
    ).toBe(true)
    expect(
      (management.get('[data-testid="external-access-toggle"]').element as HTMLButtonElement).disabled
    ).toBe(true)
    expect(
      (management.get('[data-testid="rotate-tokens-btn"]').element as HTMLButtonElement).disabled
    ).toBe(true)
    expect(wrapper.get('[data-testid="developer-connect-panel"]').text()).toContain('Copy address')
    expect(wrapper.html()).not.toContain('raw-inf-secret-token')
  })

  it('D08 C 开发者分页箭头键切换后焦点随选中标签移动', async () => {
    const devBridge = createMockDeveloperBridge()
    const host = document.createElement('div')
    document.body.appendChild(host)
    const { wrapper } = await mountDeveloperPage(devBridge, 'zh-CN', host)
    const serviceTab = wrapper.get('[data-testid="dev-tab-service"]')
    ;(serviceTab.element as HTMLElement).focus()
    await serviceTab.trigger('keydown', { key: 'ArrowRight' })
    await flushPromises()
    expect(document.activeElement).toBe(wrapper.get('[data-testid="dev-tab-api"]').element)
    wrapper.unmount()
    host.remove()
  })
})
