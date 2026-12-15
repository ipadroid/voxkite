import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ModelsPage from '@/pages/ModelsPage.vue'
import { createDesktopI18n } from '@/locales'
import { setModelsBridge, type ModelsBridge } from '@/services/models'
import type {
  ModelDetail,
  ModelDirectoryInfo,
  ModelProgressEvent,
  ModelViewItem,
  ResourceOverview
} from '@/types/models'

function createMockModelsBridge() {
  const listeners = new Map<string, Array<(payload: unknown) => void>>()

  const baseModels: ModelViewItem[] = [
    {
      id: 'silero-vad',
      version: 'v4',
      provider: 'sherpa-onnx',
      task: 'vad',
      format: 'onnx',
      quantization: 'fp32',
      verification: 'verified',
      capabilities: ['vad:speech_detection'],
      license: 'MIT',
      commercialUse: 'allowed',
      redistribution: 'restricted',
      archiveSizeBytes: 643854,
      state: 'READY',
      refCount: 1,
      recommended: true,
      requiredForOnboarding: true,
      requiresLicenseConfirm: true,
      commercialWarning: false,
      abilityGroup: 'asr_vad',
      approvedForBasic: true,
      defaultForAbility: true,
      installedOnDisk: true,
      diskSizeBytes: 643854,
      downloadable: true,
      canLoad: false,
      canUnload: false,
      canDelete: false,
      leaseProtected: true
    },
    {
      id: 'sensevoice-int8',
      version: '2024-07-17',
      provider: 'sherpa-onnx',
      task: 'asr',
      format: 'onnx',
      quantization: 'int8',
      verification: 'verified',
      capabilities: ['offline'],
      license: 'FunASR Model Open Source License Agreement v1.1',
      commercialUse: 'unknown',
      redistribution: 'restricted',
      archiveSizeBytes: 163002883,
      state: 'READY',
      refCount: 0,
      recommended: true,
      requiredForOnboarding: true,
      requiresLicenseConfirm: true,
      commercialWarning: true,
      abilityGroup: 'asr_vad',
      approvedForBasic: true,
      defaultForAbility: true,
      installedOnDisk: true,
      diskSizeBytes: 163002883,
      downloadable: true,
      canLoad: false,
      canUnload: true,
      canDelete: true,
      leaseProtected: false
    },
    {
      id: 'kokoro-int8-multi-lang-v1_1',
      version: 'v1_1',
      provider: 'sherpa-onnx',
      task: 'tts',
      format: 'onnx',
      quantization: 'int8',
      verification: 'verified',
      capabilities: ['voices:103'],
      license: 'Apache-2.0',
      commercialUse: 'allowed',
      redistribution: 'restricted',
      archiveSizeBytes: 120000000,
      state: 'ABSENT',
      refCount: 0,
      recommended: false,
      requiredForOnboarding: false,
      requiresLicenseConfirm: true,
      commercialWarning: false,
      abilityGroup: 'tts',
      approvedForBasic: true,
      defaultForAbility: true,
      installedOnDisk: false,
      diskSizeBytes: 0,
      downloadable: true,
      canLoad: false,
      canUnload: false,
      canDelete: false,
      leaseProtected: false
    },
    {
      id: 'qwen3-0.6b-q4-k-m',
      version: 'v1',
      provider: 'llamacpp',
      task: 'llm',
      format: 'gguf',
      quantization: 'Q4_K_M',
      verification: 'verified',
      capabilities: ['rewrite'],
      license: 'Apache-2.0',
      commercialUse: 'allowed',
      redistribution: 'restricted',
      archiveSizeBytes: 420000000,
      state: 'INSTALLED',
      refCount: 0,
      recommended: false,
      requiredForOnboarding: false,
      requiresLicenseConfirm: true,
      commercialWarning: false,
      abilityGroup: 'text',
      approvedForBasic: true,
      defaultForAbility: true,
      installedOnDisk: true,
      localPath: '/tmp/models/qwen3-0.6b-q4-k-m/v1',
      diskSizeBytes: 420000000,
      downloadable: true,
      canLoad: true,
      canUnload: false,
      canDelete: true,
      leaseProtected: false
    },
    {
      id: 'parakeet-tdt-0.6b-v3-int8',
      version: 'v3',
      provider: 'sherpa-onnx',
      task: 'asr',
      format: 'onnx',
      quantization: 'int8',
      verification: 'unverified',
      capabilities: ['offline'],
      license: 'unknown',
      commercialUse: 'unknown',
      redistribution: 'unknown',
      archiveSizeBytes: 600000000,
      state: 'ABSENT',
      refCount: 0,
      recommended: false,
      requiredForOnboarding: false,
      requiresLicenseConfirm: true,
      commercialWarning: true,
      abilityGroup: 'asr_vad',
      approvedForBasic: false,
      defaultForAbility: false,
      installedOnDisk: false,
      diskSizeBytes: 0,
      downloadable: false,
      canLoad: false,
      canUnload: false,
      canDelete: false,
      leaseProtected: false
    }
  ]

  const overview: ResourceOverview = {
    connState: 'connected',
    ownership: 'managed',
    endpoint: 'http://127.0.0.1:18080',
    healthy: true,
    ready: true,
    cpuPercent: 12.5,
    memoryBytes: 268435456,
    activeTasks: 1,
    loadedModels: 2,
    idleLoadedModels: 1,
    inUseModels: 1,
    audioBudget: {
      totalBytes: 16 * 1024 * 1024,
      usedBytes: 2 * 1024 * 1024,
      freeBytes: 14 * 1024 * 1024,
      uncappedBytes: 0,
      globalBytes: 0,
      activeLeases: 1,
      rejected: 0
    },
    performanceMode: 'balanced',
    idleModelIds: ['sensevoice-int8'],
    inUseModelIds: ['silero-vad'],
    collectedAt: '2026-12-13T00:00:00Z'
  }

  let dirInfo: ModelDirectoryInfo = {
    currentDir: '/Users/test/Library/Application Support/Voxkite/model-library/store',
    configuredDir: '',
    defaultDir: '/Users/test/Library/Application Support/Voxkite/model-library/store',
    exists: true,
    ownership: 'managed'
  }

  const bridge: ModelsBridge = {
    listCatalog: vi.fn(async (_advanced: boolean) => baseModels),
    getModelDirectory: vi.fn(async () => ({ ...dirInfo })),
    getAutoLoadModels: vi.fn(async () =>
      baseModels.filter((m) => m.autoLoad).map((m) => m.id)
    ),
    setAutoLoadModel: vi.fn(async (id: string, enabled: boolean) => {
      for (const m of baseModels) {
        if (m.id === id) m.autoLoad = enabled
      }
      return baseModels.filter((m) => m.autoLoad).map((m) => m.id)
    }),
    setModelDirectory: vi.fn(async (dir: string) => {
      dirInfo = {
        ...dirInfo,
        configuredDir: dir,
        currentDir: dir || dirInfo.defaultDir
      }
      return { ...dirInfo }
    }),
    pickModelDirectory: vi.fn(async () => '/Users/test/CustomModels'),
    getModelDetail: vi.fn(async (id: string): Promise<ModelDetail> => {
      const found = baseModels.find((m) => m.id === id)
      if (!found) {
        throw { code: 'NOT_FOUND', message: 'not found', retryable: false }
      }
      return {
        ...found,
        files: [{ relativePath: 'model.onnx', size: found.archiveSizeBytes, sha256: 'abc123' }],
        totalFileBytes: found.archiveSizeBytes
      }
    }),
    getModelStatus: vi.fn(async (id: string) => {
      const found = baseModels.find((m) => m.id === id)!
      return {
        id: found.id,
        version: found.version,
        provider: found.provider,
        task: found.task,
        verification: found.verification,
        capabilities: found.capabilities,
        state: found.state,
        refCount: found.refCount
      }
    }),
    installModel: vi.fn(async (id: string, acceptedLicense: boolean) => {
      if (!acceptedLicense) {
        throw { code: 'LICENSE_NOT_ACCEPTED', message: 'license required', retryable: false }
      }
      return {
        operationId: `op-${id}`,
        modelId: id,
        stage: 'downloading'
      }
    }),
    cancelInstall: vi.fn(async () => {}),
    loadModel: vi.fn(async (id: string) => ({ modelId: id, action: 'load', state: 'loading' })),
    unloadModel: vi.fn(async (id: string) => ({ modelId: id, action: 'unload', state: 'unloaded' })),
    deleteModel: vi.fn(async (id: string) => ({ modelId: id, removed: true })),
    getResourceOverview: vi.fn(async () => overview),
    releaseIdleModels: vi.fn(async () => ({
      released: ['sensevoice-int8'],
      skipped: { 'silero-vad': '正在被 1 个任务占用' }
    })),
    onEvent<T>(eventName: string, handler: (payload: T) => void): () => void {
      const list = listeners.get(eventName) ?? []
      list.push(handler as (payload: unknown) => void)
      listeners.set(eventName, list)
      return () => {
        const current = listeners.get(eventName) ?? []
        listeners.set(
          eventName,
          current.filter((item) => item !== handler)
        )
      }
    }
  }

  function emit(eventName: string, payload: unknown) {
    const list = listeners.get(eventName) ?? []
    for (const fn of list) {
      fn(payload)
    }
  }

  return { bridge, emit }
}

describe('ModelsPage (UI06 / UI15)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('prepares only missing speech components, shows real bytes and waits for cancel acknowledgement', async () => {
    const { bridge, emit } = createMockModelsBridge()
    const list = await bridge.listCatalog(true)
    for (const model of list.filter(m => m.recommended)) {
      model.supportsKit = true
      model.canDownload = true
      if (model.id === 'sensevoice-int8') {
        model.state = 'ABSENT'
        model.installedOnDisk = false
      }
    }
    setModelsBridge(bridge)
    const wrapper = mount(ModelsPage, { global: { plugins: [createDesktopI18n('zh-CN')] } })
    await flushPromises()
    const button = wrapper.get('[data-testid="kit-install"]')
    expect(button.attributes('disabled')).toBeDefined()
    expect(wrapper.get('[data-testid="speech-kit"]').text()).toContain('155.5 MiB')
    await wrapper.get('[data-testid="kit-license"]').setValue(true)
    await button.trigger('click')
    await flushPromises()
    expect(bridge.installModel).toHaveBeenCalledWith('dictation-basic', true)
    const ev = { operationId:'op-dictation-basic',modelId:'dictation-basic',stage:'downloading',bytesDone:42,bytesTotal:100,cancelable:true,updatedAt:new Date().toISOString() }
    emit('model.progress',ev)
    await flushPromises()
    expect(wrapper.get('[data-testid="speech-kit"]').text()).toContain('42%')
    await wrapper.get('[data-testid="kit-cancel"]').trigger('click')
    await flushPromises()
    expect(bridge.cancelInstall).toHaveBeenCalledWith('op-dictation-basic')
    expect(wrapper.get('[data-testid="speech-kit"]').text()).toContain('42%')
    emit('model.progress',{...ev,stage:'cancelled'})
    await flushPromises()
    expect(wrapper.find('[data-testid="kit-install"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('shows all supported models by default, filters by ability tabs, and toggles technical details', async () => {
    const { bridge } = createMockModelsBridge()
    setModelsBridge(bridge)

    const wrapper = mount(ModelsPage, {
      global: {
        plugins: [createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    // 默认直接展示全部支持的模型（含社区/实验模型），并准确显示 已下载 / 已加载 / 未下载 与 社区/实验 文案
    expect(wrapper.find('[data-testid="models-catalog-table"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="model-row-silero-vad"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="model-row-parakeet-tdt-0.6b-v3-int8"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="model-row-parakeet-tdt-0.6b-v3-int8"]').text()).toContain('社区/实验')
    expect(wrapper.find('[data-testid="model-row-qwen3-0.6b-q4-k-m"]').text()).toContain('已安装')
    expect(wrapper.find('[data-testid="model-row-sensevoice-int8"]').text()).toContain('已加载')
    expect(wrapper.find('[data-testid="model-row-kokoro-int8-multi-lang-v1_1"]').text()).toContain('可下载')
    expect(wrapper.find('[data-testid="install-btn-kokoro-int8-multi-lang-v1_1"]').text()).toContain('下载')

    // 按能力分类 Tab 筛选
    await wrapper.find('[data-testid="ability-tab-tts"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="model-row-kokoro-int8-multi-lang-v1_1"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="model-row-silero-vad"]').exists()).toBe(false)

    await wrapper.find('[data-testid="ability-tab-all"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="model-row-silero-vad"]').exists()).toBe(true)

    // 高级模式控制详细技术字段展示（版本、量化、引擎等）
    expect(wrapper.find('[data-testid="tech-meta-sensevoice-int8"]').exists()).toBe(false)
    await wrapper.find('[data-testid="advanced-mode-toggle"]').setValue(true)
    await flushPromises()
    expect(wrapper.find('[data-testid="tech-meta-sensevoice-int8"]').exists()).toBe(true)
  })

  it('configures custom model directory with picker, apply and reset', async () => {
    const { bridge } = createMockModelsBridge()
    setModelsBridge(bridge)

    const wrapper = mount(ModelsPage, {
      global: {
        plugins: [createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="model-directory-card"]').exists()).toBe(true)

    // 目录默认折叠（路径按需展开，不在折叠头重复展示），展开后才可操作
    expect(wrapper.find('[data-testid="directory-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.find('[data-testid="model-dir-input"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="current-model-dir"]').exists()).toBe(false)
    await wrapper.find('[data-testid="directory-toggle"]').trigger('click')
    expect(wrapper.find('[data-testid="directory-toggle"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.find('[data-testid="model-dir-input"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="current-model-dir"]').text()).toContain('model-library/store')

    await wrapper.find('[data-testid="pick-model-dir-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.pickModelDirectory).toHaveBeenCalledTimes(1)
    expect(bridge.setModelDirectory).toHaveBeenCalledWith('/Users/test/CustomModels')
    expect(wrapper.find('[data-testid="current-model-dir"]').text()).toContain('/Users/test/CustomModels')

    await wrapper.find('[data-testid="reset-model-dir-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.setModelDirectory).toHaveBeenCalledWith('')
  })

  it('enforces license confirmation, shows download progress, failure retry and cancel', async () => {
    const { bridge, emit } = createMockModelsBridge()
    setModelsBridge(bridge)

    const wrapper = mount(ModelsPage, {
      global: {
        plugins: [createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    // 打开未安装的 kokoro TTS 模型详情
    await wrapper.find('[data-testid="install-btn-kokoro-int8-multi-lang-v1_1"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="model-detail-dialog"]').exists()).toBe(true)

    // 未勾选许可确认点击安装，应拦截且不调用后端 installModel
    await wrapper.find('[data-testid="dialog-install-btn"]').trigger('click')
    expect(bridge.installModel).not.toHaveBeenCalled()

    // 勾选许可后点击安装，进入下载不定进度状态
    await wrapper.find('[data-testid="accept-license-checkbox"]').setValue(true)
    await wrapper.find('[data-testid="dialog-install-btn"]').trigger('click')
    await flushPromises()

    expect(bridge.installModel).toHaveBeenCalledWith('kokoro-int8-multi-lang-v1_1', true)
    expect(wrapper.find('[data-testid="download-progress-box"]').exists()).toBe(true)

    // 取消下载
    await wrapper.find('[data-testid="dialog-cancel-install-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.cancelInstall).toHaveBeenCalledWith('op-kokoro-int8-multi-lang-v1_1')

    // 模拟下载失败事件，展示失败原因与重试入口
    const failedEv: ModelProgressEvent = {
      operationId: 'op-kokoro-int8-multi-lang-v1_1',
      modelId: 'kokoro-int8-multi-lang-v1_1',
      stage: 'failed',
      bytesDone: 0,
      bytesTotal: -1,
      error: {
        code: 'CHECKSUM_MISMATCH',
        message: '模型文件哈希校验未通过，已阻止激活',
        retryable: true
      },
      updatedAt: '2026-12-13T00:00:01Z'
    }
    emit('model.progress', failedEv)
    await flushPromises()

    expect(wrapper.find('[data-testid="detail-error-box"]').text()).toContain('哈希校验未通过')
    expect(wrapper.find('[data-testid="dialog-install-btn"]').text()).toContain('重试')
  })

  it('disables unload and delete for lease-protected models and supports idle release & safe delete', async () => {
    const { bridge } = createMockModelsBridge()
    setModelsBridge(bridge)

    const wrapper = mount(ModelsPage, {
      global: {
        plugins: [createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    // 1. 驻留概览默认折叠，展开后查看数字并释放空闲内存
    expect(wrapper.find('[data-testid="residency-toggle"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.find('[data-testid="overview-loaded"]').exists()).toBe(false)
    await wrapper.find('[data-testid="residency-toggle"]').trigger('click')
    expect(wrapper.find('[data-testid="residency-toggle"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.find('[data-testid="overview-loaded"]').text()).toBe('2')
    expect(wrapper.find('[data-testid="overview-idle"]').text()).toBe('1')
    expect(wrapper.find('[data-testid="overview-in-use"]').text()).toBe('1')

    await wrapper.find('[data-testid="release-idle-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.releaseIdleModels).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="release-idle-notice"]').text()).toContain('已从内存卸载 1 个模型')

    // 2. Lease 占用中的 silero-vad (refCount=1) 禁用卸载与删除
    expect((wrapper.find('[data-testid="unload-btn-silero-vad"]').element as HTMLButtonElement).disabled).toBe(true)

    await wrapper.find('[data-testid="detail-btn-silero-vad"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="lease-protected-notice"]').exists()).toBe(true)
    expect((wrapper.find('[data-testid="dialog-unload-btn"]').element as HTMLButtonElement).disabled).toBe(true)
    expect((wrapper.find('[data-testid="dialog-delete-btn"]').element as HTMLButtonElement).disabled).toBe(true)

    // 3. 无占用的已安装模型 qwen3-0.6b-q4-k-m 允许安全删除（需二次确认）
    await wrapper.find('[data-testid="detail-btn-qwen3-0.6b-q4-k-m"]').trigger('click')
    await flushPromises()
    expect((wrapper.find('[data-testid="dialog-delete-btn"]').element as HTMLButtonElement).disabled).toBe(false)

    await wrapper.find('[data-testid="dialog-delete-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="delete-confirm-box"]').exists()).toBe(true)

    await wrapper.find('[data-testid="confirm-delete-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.deleteModel).toHaveBeenCalledWith('qwen3-0.6b-q4-k-m')
  })

  it('区分已加载(绿色圆点)与已下载(淡蓝)状态徽章、防折行并支持加载中状态与自启加载切换', async () => {
    const { bridge } = createMockModelsBridge()
    setModelsBridge(bridge)

    // 将 qwen3-0.6b-q4-k-m 设为已下载未加载，并测试 loadModel 挂起时的加载中状态
    let resolveLoad!: (val: { modelId: string; action: string; state: string }) => void
    bridge.loadModel = vi.fn(
      () =>
        new Promise((resolve) => {
          resolveLoad = resolve
        })
    )

    const wrapper = mount(ModelsPage, {
      global: {
        plugins: [createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    // 1. 已加载 READY（sensevoice-int8）使用绿色样式与亮绿实心圆点，且禁止折行
    const readyBadge = wrapper.find('[data-testid="model-state-badge-sensevoice-int8"]')
    expect(readyBadge.exists()).toBe(true)
    expect(readyBadge.classes()).toContain('whitespace-nowrap')
    expect(readyBadge.classes().join(' ')).toContain('var(--green)')
    expect(readyBadge.find('[data-testid="loaded-dot-sensevoice-int8"]').exists()).toBe(true)

    // 2. 已下载 INSTALLED（qwen3-0.6b-q4-k-m）使用淡蓝色样式，与绿色明显区分
    const installedBadge = wrapper.find('[data-testid="model-state-badge-qwen3-0.6b-q4-k-m"]')
    expect(installedBadge.exists()).toBe(true)
    expect(installedBadge.classes()).toContain('whitespace-nowrap')
    expect(installedBadge.classes().join(' ')).toContain('var(--accent-light)')

    // 3. 点击加载按钮显示「加载中...」与旋转图标，完成后恢复
    await wrapper.find('[data-testid="load-btn-qwen3-0.6b-q4-k-m"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="load-btn-qwen3-0.6b-q4-k-m"]').text()).toContain('正在加载')
    resolveLoad({ modelId: 'qwen3-0.6b-q4-k-m', action: 'load', state: 'READY' })
    await flushPromises()

    // 4. 点击「启动加载」星标切换自启加载模型
    const autoLoadBtn = wrapper.find('[data-testid="autoload-btn-sensevoice-int8"]')
    expect(autoLoadBtn.exists()).toBe(true)
    await autoLoadBtn.trigger('click')
    await flushPromises()
    expect(bridge.setAutoLoadModel).toHaveBeenCalledWith('sensevoice-int8', true)
    expect(wrapper.find('[data-testid="autoload-summary"]').text()).toContain('1')
  })

  it('Parakeet 必须在受管服务详情明确启用，忙时保留重试，不自动加载，可撤销', async () => {
    const { bridge } = createMockModelsBridge()
    const model = (await bridge.listCatalog(true)).find(m => m.id.startsWith('parakeet-'))!
    Object.assign(model, { state: 'VERIFIED', installedOnDisk: true, canLoad: true })
    const toggle = vi.fn(async (enabled: boolean) => { model.localParakeetEnabled = enabled })
      .mockRejectedValueOnce({ code: 'BUSY', message: '正在使用', retryable: true })
    bridge.setLocalParakeetEnabled = toggle
    setModelsBridge(bridge)
    const wrapper = mount(ModelsPage, { global: { plugins: [createDesktopI18n('zh-CN')] } })
    await flushPromises()
    expect(wrapper.find(`[data-testid="load-btn-${model.id}"]`).exists()).toBe(false)
    await wrapper.get(`[data-testid="detail-btn-${model.id}"]`).trigger('click')
    await flushPromises()
    expect(toggle).not.toHaveBeenCalled()
    const button = () => wrapper.get('[data-testid="parakeet-toggle"]')
    expect(button().text()).toContain('启用')
    expect(wrapper.find('[data-testid="dialog-load-btn"]').exists()).toBe(false)
    await button().trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="detail-error-box"]').text()).toContain('正在使用')
    await button().trigger('click')
    await flushPromises()
    expect(toggle).toHaveBeenLastCalledWith(true)
    expect(bridge.loadModel).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="dialog-load-btn"]').exists()).toBe(true)
    await button().trigger('click')
    await flushPromises()
    expect(toggle).toHaveBeenLastCalledWith(false)
    expect(wrapper.find('[data-testid="dialog-load-btn"]').exists()).toBe(false)
  })

  it('仅加载 VAD 不能显示转写已就绪，也不应累计多个候选模型的下载体积', async () => {
    const { bridge } = createMockModelsBridge()
    const models = await bridge.listCatalog(true)
    const asr = models.find(m => m.id === 'sensevoice-int8')!
    Object.assign(asr, { state: 'ABSENT', installedOnDisk: false, diskSizeBytes: 0 })
    setModelsBridge(bridge)
    const wrapper = mount(ModelsPage, { global: { plugins: [createDesktopI18n('zh-CN')] } })
    await flushPromises()
    const card = wrapper.get('[data-testid="capability-asr_vad"]')
    expect(card.text()).toContain('缺模型')
    expect(card.text()).toContain('155.5 MB')
    expect(card.text()).not.toContain('可用（已加载）')
    expect(wrapper.get('[data-testid="capability-guide"]').attributes('open')).toBeUndefined()
  })

  it('能力优先首屏：转写/朗读/润色引导真实状态、空间与下一步，全部模型仍可管理', async () => {
    const { bridge } = createMockModelsBridge()
    setModelsBridge(bridge)

    const wrapper = mount(ModelsPage, {
      global: {
        plugins: [createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    // 首屏能力引导在模型表之前，且不伪造状态/空间（字段来自 mock 的真实模型条目）
    const html = wrapper.html()
    expect(html.indexOf('capability-guide')).toBeLessThan(html.indexOf('models-catalog-table'))
    const guide = wrapper.find('[data-testid="capability-guide"]')
    expect(guide.text()).toContain('我要转写')
    expect(guide.text()).toContain('我要朗读')
    expect(guide.text()).toContain('我要润色')

    // 转写：silero-vad / sensevoice-int8 已加载可用，下一步可直接使用
    const asrCard = wrapper.find('[data-testid="capability-asr_vad"]')
    expect(asrCard.text()).toContain('可用（已加载）')
    expect(asrCard.text()).toContain('silero-vad')
    expect(asrCard.text()).toContain('sensevoice-int8')
    expect(asrCard.text()).toContain('下一步')
    expect(asrCard.text()).toContain('可直接使用')

    // 朗读：kokoro 未下载，显示所需下载空间（120000000 -> 114.4 MB）与下载下一步
    const ttsCard = wrapper.find('[data-testid="capability-tts"]')
    expect(ttsCard.text()).toContain('缺模型')
    expect(ttsCard.text()).toContain('kokoro-int8-multi-lang-v1_1')
    expect(ttsCard.text()).toContain('114.4 MB')
    expect(ttsCard.text()).toContain('下载 kokoro-int8-multi-lang-v1_1')

    // 润色：qwen3 已安装待加载（420000000 -> 400.5 MB），下一步按钮直接加载
    const textCard = wrapper.find('[data-testid="capability-text"]')
    expect(textCard.text()).toContain('已安装，待加载')
    expect(textCard.text()).toContain('qwen3-0.6b-q4-k-m')
    expect(textCard.text()).toContain('400.5 MB')
    await wrapper.find('[data-testid="capability-action-text"]').trigger('click')
    await flushPromises()
    expect(bridge.loadModel).toHaveBeenCalledWith('qwen3-0.6b-q4-k-m')

    // 向量能力无模型：明确暂无且给出下一步，不伪造可用模型
    const embCard = wrapper.find('[data-testid="capability-embedding"]')
    expect(embCard.text()).toContain('暂无模型')

    // 全部模型仍可找可管理（含未验证候选 parakeet），能力引导不隐藏目录
    expect(wrapper.find('[data-testid="model-row-parakeet-tdt-0.6b-v3-int8"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="detail-btn-parakeet-tdt-0.6b-v3-int8"]').exists()).toBe(true)
    // 紧凑行：无宽表格横滚，单主操作+详情/更多；许可限制与占用原因仍在行内显眼
    expect(wrapper.find('[data-testid="models-catalog-table"] table').exists()).toBe(false)
    expect(wrapper.find('[data-testid="model-row-parakeet-tdt-0.6b-v3-int8"]').text()).toContain('商用许可待确认')
    expect(wrapper.find('[data-testid="model-row-silero-vad"]').text()).toContain('占用中')
    expect(wrapper.find('[data-testid="more-btn-sensevoice-int8"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="more-panel-sensevoice-int8"]').text()).toContain('FunASR')
    expect(wrapper.find('[data-testid="autoload-btn-sensevoice-int8"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="load-btn-qwen3-0.6b-q4-k-m"]').exists()).toBe(true)

    // 目录与驻留默认折叠且能展开操作
    expect(wrapper.find('[data-testid="model-dir-input"]').exists()).toBe(false)
    await wrapper.find('[data-testid="directory-toggle"]').trigger('click')
    expect(wrapper.find('[data-testid="model-dir-input"]').exists()).toBe(true)
    await wrapper.find('[data-testid="residency-toggle"]').trigger('click')
    expect(wrapper.find('[data-testid="overview-loaded"]').text()).toBe('2')
  })

  it('删除确认快照不被刷新替换、危险确认默认聚焦取消、Esc 只关确认并返回触发点', async () => {
    const { bridge } = createMockModelsBridge()
    setModelsBridge(bridge)

    const origDetail = bridge.getModelDetail
    let detailCalls = 0
    bridge.getModelDetail = vi.fn(async (id: string) => {
      const detail = await origDetail(id)
      detailCalls += 1
      if (detailCalls > 1 && id === 'qwen3-0.6b-q4-k-m') {
        return {
          ...detail,
          id: 'replaced-model',
          version: 'v999',
          task: 'tts',
          abilityGroup: 'tts' as ModelDetail['abilityGroup'],
          diskSizeBytes: 1024
        }
      }
      return detail
    })

    const host = document.createElement('div')
    document.body.appendChild(host)
    const wrapper = mount(ModelsPage, {
      attachTo: host,
      global: {
        plugins: [createDesktopI18n('zh-CN')]
      }
    })
    try {
      await flushPromises()

      const detailBtn = wrapper.find('[data-testid="detail-btn-qwen3-0.6b-q4-k-m"]')
      ;(detailBtn.element as HTMLElement).focus()
      await detailBtn.trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="model-detail-dialog"]').exists()).toBe(true)
      // 释放内存与删除本机文件明确区分
      expect(wrapper.find('[data-testid="model-detail-dialog"]').text()).toContain('不删除本机文件')

      const deleteBtn = wrapper.find('[data-testid="dialog-delete-btn"]')
      ;(deleteBtn.element as HTMLElement).focus()
      await deleteBtn.trigger('click')
      await flushPromises()

      const confirmBox = wrapper.find('[data-testid="delete-confirm-box"]')
      expect(confirmBox.exists()).toBe(true)
      // 确认展示选定模型名/版本/空间/影响能力与删除本机文件语义
      expect(confirmBox.text()).toContain('qwen3-0.6b-q4-k-m')
      expect(confirmBox.text()).toContain('v1')
      expect(confirmBox.text()).toContain('400.5 MB')
      expect(confirmBox.text()).toContain('文本处理')
      expect(confirmBox.text()).toContain('删除本机文件')
      // 危险确认默认聚焦取消
      expect(document.activeElement).toBe(wrapper.find('[data-testid="cancel-delete-btn"]').element)

      // 列表/详情刷新返回另一模型时，确认目标保持快照不变
      await wrapper.find('[data-testid="refresh-models-btn"]').trigger('click')
      await flushPromises()
      const confirmAfterRefresh = wrapper.find('[data-testid="delete-confirm-box"]')
      expect(confirmAfterRefresh.exists()).toBe(true)
      expect(confirmAfterRefresh.text()).toContain('qwen3-0.6b-q4-k-m')
      expect(confirmAfterRefresh.text()).toContain('v1')
      expect(confirmAfterRefresh.text()).toContain('400.5 MB')
      expect(confirmAfterRefresh.text()).not.toContain('v999')
      expect(confirmAfterRefresh.text()).not.toContain('replaced-model')
      expect(bridge.deleteModel).not.toHaveBeenCalled()

      // Esc 只关闭确认层、对话框保持打开，焦点返回删除触发按钮
      window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
      await flushPromises()
      expect(wrapper.find('[data-testid="delete-confirm-box"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="model-detail-dialog"]').exists()).toBe(true)
      expect(document.activeElement).toBe(wrapper.find('[data-testid="dialog-delete-btn"]').element)

      // 再次打开确认后点取消：只关确认层且不调用删除，焦点回删除按钮
      await wrapper.find('[data-testid="dialog-delete-btn"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="delete-confirm-box"]').exists()).toBe(true)
      await wrapper.find('[data-testid="cancel-delete-btn"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="delete-confirm-box"]').exists()).toBe(false)
      expect(document.activeElement).toBe(wrapper.find('[data-testid="dialog-delete-btn"]').element)
      expect(bridge.deleteModel).not.toHaveBeenCalled()
    } finally {
      wrapper.unmount()
      host.remove()
    }
  })

  it('删除进行中不可重复请求，错误不误报成功并保留确认可重试，成功后关闭确认', async () => {
    const { bridge } = createMockModelsBridge()
    setModelsBridge(bridge)

    let rejectFirst!: (err: unknown) => void
    let deleteCalls = 0
    bridge.deleteModel = vi.fn(async (id: string) => {
      deleteCalls += 1
      if (deleteCalls === 1) {
        return new Promise((_resolve, reject) => {
          rejectFirst = reject
        })
      }
      return { modelId: id, removed: true }
    })

    const wrapper = mount(ModelsPage, {
      global: {
        plugins: [createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    await wrapper.find('[data-testid="detail-btn-qwen3-0.6b-q4-k-m"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="dialog-delete-btn"]').trigger('click')
    await flushPromises()

    await wrapper.find('[data-testid="confirm-delete-btn"]').trigger('click')
    await wrapper.find('[data-testid="confirm-delete-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.deleteModel).toHaveBeenCalledTimes(1)
    expect(bridge.deleteModel).toHaveBeenCalledWith('qwen3-0.6b-q4-k-m')
    // 进行中确认框保持打开（未误报成功关闭）
    expect(wrapper.find('[data-testid="delete-confirm-box"]').exists()).toBe(true)

    rejectFirst({ code: 'MODEL_IN_USE', message: '模型正被占用，未删除', retryable: true })
    await flushPromises()
    // 错误路径：确认框保留、展示具体错误、可再次确认重试
    expect(wrapper.find('[data-testid="delete-confirm-box"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="detail-error-box"]').text()).toContain('未删除')
    expect((wrapper.find('[data-testid="confirm-delete-btn"]').element as HTMLButtonElement).disabled).toBe(false)

    await wrapper.find('[data-testid="confirm-delete-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.deleteModel).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="delete-confirm-box"]').exists()).toBe(false)
  })

  it('英文与未知字段：版本/空间缺失显示 Unknown，未知状态与零空间不伪造', async () => {
    const { bridge } = createMockModelsBridge()
    setModelsBridge(bridge)

    const origList = bridge.listCatalog
    bridge.listCatalog = vi.fn(async (advanced: boolean) => {
      const list = await origList(advanced)
      return list.map((m) =>
        m.id === 'sensevoice-int8'
          ? { ...m, state: 'unknown', installedOnDisk: false, diskSizeBytes: 0, archiveSizeBytes: 0 }
          : m
      )
    })
    const origDetail = bridge.getModelDetail
    bridge.getModelDetail = vi.fn(async (id: string) => {
      const detail = await origDetail(id)
      if (id === 'sensevoice-int8') {
        return { ...detail, version: '', diskSizeBytes: 0, task: '' }
      }
      return detail
    })

    const wrapper = mount(ModelsPage, {
      global: {
        plugins: [createDesktopI18n('en')]
      }
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="capability-guide"]').text()).toContain('Transcribe')
    // 未知状态徽章与零空间显示 Unknown，不伪造数值
    expect(wrapper.find('[data-testid="model-state-badge-sensevoice-int8"]').text()).toContain('Unknown')
    expect(wrapper.find('[data-testid="model-row-sensevoice-int8"]').text()).toContain('Unknown')

    await wrapper.find('[data-testid="detail-btn-sensevoice-int8"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="dialog-delete-btn"]').trigger('click')
    await flushPromises()
    const confirmBox = wrapper.find('[data-testid="delete-confirm-box"]')
    expect(confirmBox.exists()).toBe(true)
    expect(confirmBox.text()).toContain('sensevoice-int8')
    expect(confirmBox.text()).toContain('Unknown')
    expect(confirmBox.text()).toContain('deleting local files')
  })
})
