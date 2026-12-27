import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import App from '@/App.vue'
import { useRewriteStore } from '@/stores/rewrite'
import { useDictationStore } from '@/stores/dictation'
import HomePage from '@/pages/HomePage.vue'
import ServiceControlDialog from '@/components/ServiceControlDialog.vue'
import { routes } from '@/router'
import { createDesktopI18n } from '@/locales'
import { setRuntimeBridge, type RuntimeBridge } from '@/services/runtime'
import { createEmptySnapshot, useRuntimeStore } from '@/stores/runtime'
import { setDictationBridge, type DictationBridge } from '@/services/dictation'
import { setPreferenceBridge, getPreferenceBridge, type PreferenceBridge } from '@/services/preferences'
import { setModelsBridge, wailsModelsBridge } from '@/services/models'
import { createDefaultPreferences, usePreferenceStore } from '@/stores/preferences'
import { setProfileBridge, type ProfileBridge } from '@/services/profiles'
import SidebarNav from '@/components/SidebarNav.vue'
import type { RuntimeSnapshot } from '@/types/runtime'

function createMockBridge(initial?: Partial<RuntimeSnapshot>): RuntimeBridge & {
  emit: (event: string, payload: unknown) => void
} {
  const listeners = new Map<string, Array<(payload: unknown) => void>>()
  let current: RuntimeSnapshot = {
    ...createEmptySnapshot(),
    ...initial
  }
  return {
    connect: vi.fn(async () => current),
    connectOrStart: vi.fn(async () => current),
    snapshot: vi.fn(async () => current),
    capabilities: vi.fn(async () => current.capabilities),
    startManaged: vi.fn(async () => current),
    stopManaged: vi.fn(async () => current),
    forceStopManaged: vi.fn(async () => current),
    restartManaged: vi.fn(async () => current),
    releaseIdleModels: vi.fn(async () => ({ released: ['sensevoice-int8'] })),
    getKeepModelsResident: vi.fn(async () => Boolean(current.keepModelsResident)),
    setKeepModelsResident: vi.fn(async (keep: boolean) => {
      current = { ...current, keepModelsResident: keep }
      return current
    }),
    onEvent<T>(eventName: string, handler: (payload: T) => void) {
      const list = listeners.get(eventName) ?? []
      list.push(handler as (payload: unknown) => void)
      listeners.set(eventName, list)
      return () => {
        const cur = listeners.get(eventName) ?? []
        listeners.set(
          eventName,
          cur.filter((fn) => fn !== handler)
        )
      }
    },
    emit(event: string, payload: unknown) {
      if (event === 'runtime.status' && payload && typeof payload === 'object') {
        current = payload as RuntimeSnapshot
      }
      for (const fn of listeners.get(event) ?? []) {
        fn(payload)
      }
    }
  }
}

describe('Voxkite Desktop V2 Frontend (D01)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('支持全部 8 个一级路由切换且无异常', async () => {
    const bridge = createMockBridge()
    setRuntimeBridge(bridge)

    const router = createRouter({
      history: createMemoryHistory(),
      routes
    })
    await router.push('/')
    await router.isReady()

    const wrapper = mount(App, {
      global: {
        plugins: [createPinia(), router, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    const expectedPaths = ['/', '/asr', '/tts', '/text', '/dictation', '/models', '/settings', '/developer']
    for (const path of expectedPaths) {
      await router.push(path)
      await flushPromises()
      expect(router.currentRoute.value.path).toBe(path)
      expect(wrapper.find('h1').exists()).toBe(true)
      expect(wrapper.get('h1').element.closest('.window-drag')).not.toBeNull()
      expect(wrapper.find('[data-testid="window-drag-strip"]').exists()).toBe(true)
    }
  })

  it('restores the saved UI language and allows a temporary switch from the toolbar', async () => {
    const bridge = getPreferenceBridge()
    const preferences = createDefaultPreferences()
    preferences.general.language = 'en'
    setPreferenceBridge({ ...bridge, getPreferences: async () => preferences })
    setRuntimeBridge(createMockBridge())
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/')
    const i18n = createDesktopI18n('zh-CN')
    const wrapper = mount(App, { global: { plugins: [createPinia(), router, i18n] } })
    try {
      await flushPromises()
      expect(i18n.global.locale.value).toBe('en')
      expect(wrapper.text()).toContain('Speak your mind.')
      await wrapper.get('[aria-label="切换语言 / Switch Language"]').trigger('click')
      expect(i18n.global.locale.value).toBe('zh-CN')
      expect(wrapper.text()).toContain('开口即是文字')
    } finally {
      wrapper.unmount()
      setPreferenceBridge(bridge)
    }
  })

  it('R5 首页展示四个操作与真实入口，不再展示资源监控板块', async () => {
    const snap = createEmptySnapshot()
    snap.epoch = 2
    snap.connState = 'connected'
    snap.ownership = 'managed'
    snap.endpoint = 'http://127.0.0.1:51234'
    snap.resources.cpuPercent = null
    snap.resources.memoryBytes = null
    snap.resources.activeTasks = 3
    snap.capabilities.asr = { task: 'asr', status: 'available', modelId: 'sensevoice-int8' }
    snap.capabilities.tts = { task: 'tts', status: 'missing' }
    snap.capabilities.text = { task: 'text', status: 'available' }
    snap.capabilities.embedding = { task: 'embedding', status: 'missing' }

    const bridge = createMockBridge(snap)
    setRuntimeBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const store = useRuntimeStore()
    store.applySnapshot(snap)

    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/')
    await router.isReady()

    const wrapper = mount(HomePage, {
      global: {
        plugins: [pinia, router, createDesktopI18n('zh-CN')]
      }
    })

    expect(wrapper.get('#home-headline').text()).toBe('开口即是文字')
    expect(wrapper.get('.hero-note').text()).toBe('在任何应用中，自然地说出你的想法。')
    expect(wrapper.get('.home-actions').findAll('h3').map(el => el.text())).toEqual(['实时字幕','转写文件','朗读文字','整理文本'])
    expect(wrapper.text()).not.toContain('LOCAL AI')
    expect(wrapper.text()).not.toContain('资源占用')
    expect(wrapper.get('[data-testid="home-open-history"]').text()).toContain('输入历史')
    for (const [id, path] of [
      ['home-live-action','/asr'], ['home-file-action','/asr?tab=batch'], ['home-tts-action','/tts'],
      ['home-text-action','/text'], ['home-open-history','/dictation?tab=history']
    ]) {
      await wrapper.get('[data-testid="' + id + '"]').trigger('click')
      await flushPromises()
      expect(router.currentRoute.value.fullPath).toBe(path)
    }
    expect(wrapper.find('details.resources').exists()).toBe(false)
    expect(wrapper.find('[data-testid="metric-cpu"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="metric-memory"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="metric-tasks"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="metric-collected-at"]').exists()).toBe(false)
  })

  it.each([
    ['zh-CN', '资源占用', '暂不可用', '开发者接入'],
    ['en', 'Resource usage', 'Error', 'Developer Access']
  ] as const)('首页移除资源监控后，服务状态和管理入口始终可用（%s）', async (locale, label, error, developer) => {
    const pinia = createPinia()
    const store = useRuntimeStore(pinia)
    const snap = createEmptySnapshot()
    snap.connState = 'error'
    snap.resources.cpuPercent = 28
    snap.resources.memoryBytes = 200 * 1024 * 1024
    snap.resources.collectedAt = '2026-12-13T01:02:03Z'
    store.applySnapshot(snap)
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/')
    const wrapper = mount(HomePage, { global: { plugins: [pinia, router, createDesktopI18n(locale)] } })

    expect(wrapper.find('details.resources').exists()).toBe(false)
    expect(wrapper.find('details').exists()).toBe(false)
    expect(wrapper.text()).not.toContain(label)
    expect(wrapper.find('[data-testid="metric-cpu"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="metric-memory"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="metric-tasks"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="metric-collected-at"]').exists()).toBe(false)
    expect(wrapper.find(`[role="status"][aria-label="${error}"]`).exists()).toBe(true)
    const manage = wrapper.get('[data-testid="home-manage-service"]')
    await manage.trigger('click')
    expect(store.serviceDialogOpen).toBe(true)
    expect(wrapper.text()).not.toContain(developer)
    wrapper.unmount()
  })

  it('首页个人词典直接打开词典面板，侧栏语音输入仍默认打开常规设置', async () => {
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/')
    const wrapper = mount(RouterView, { global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] } })
    await wrapper.get('[data-testid="home-open-dictionary"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/dictation?tab=dictionary')
    expect(wrapper.find('[data-testid="dictionary-panel"]').exists()).toBe(true)
    await router.push('/dictation')
    await flushPromises()
    expect(wrapper.get('[data-testid="tab-general"]').attributes('aria-selected')).toBe('true')
    wrapper.unmount()
  })

  it('UI01b 首页在存在真实资源快照时也不渲染资源监控板块并保留共享契约', async () => {
    const snap = createEmptySnapshot()
    snap.epoch = 3
    snap.connState = 'connected'
    snap.ownership = 'managed'
    snap.endpoint = 'http://127.0.0.1:51234'
    snap.resources.cpuPercent = 42
    snap.resources.memoryBytes = 200 * 1024 * 1024
    snap.resources.activeTasks = 1
    snap.resources.collectedAt = '2026-12-13T01:02:03Z'

    setRuntimeBridge(createMockBridge(snap))

    const pinia = createPinia()
    setActivePinia(pinia)
    const store = useRuntimeStore()
    store.applySnapshot(snap)

    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/')
    await router.isReady()

    const wrapper = mount(HomePage, {
      global: {
        plugins: [pinia, router, createDesktopI18n('zh-CN')]
      }
    })

    // 首页不再展示资源监控 UI，但共享 runtime store 仍保留后端资源快照供其他页面使用。
    expect(wrapper.find('details.resources').exists()).toBe(false)
    expect(wrapper.find('[data-testid="metric-memory"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="metric-cpu"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="metric-tasks"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="metric-collected-at"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('200 MB')
    expect(wrapper.text()).not.toContain('42%')
    expect(store.snapshot.resources.memoryBytes).toBe(200 * 1024 * 1024)
    expect(store.snapshot.resources.cpuPercent).toBe(42)
  })

  it('UI14 服务控制弹窗：外部服务禁用停止/重启，支持 Esc 键关闭与无障碍属性', async () => {
    const snap = createEmptySnapshot()
    snap.epoch = 1
    snap.connState = 'connected'
    snap.ownership = 'external'
    snap.endpoint = 'http://127.0.0.1:18080'
    snap.externalAccess = true

    setRuntimeBridge(createMockBridge(snap))

    const pinia = createPinia()
    setActivePinia(pinia)
    const store = useRuntimeStore()
    store.applySnapshot(snap)
    store.openServiceDialog()

    const wrapper = mount(ServiceControlDialog, {
      global: {
        plugins: [pinia, createDesktopI18n('zh-CN')]
      }
    })

    const dialog = wrapper.get('[role="dialog"]')
    expect(dialog.attributes('aria-modal')).toBe('true')
    expect(wrapper.text()).toContain('外部服务 · 只读')

    const stopBtn = wrapper.findAll('button').find((b) => b.text().includes('停止服务'))
    const restartBtn = wrapper.findAll('button').find((b) => b.text().includes('重启服务'))
    expect(stopBtn?.attributes('disabled')).toBeDefined()
    expect(restartBtn?.attributes('disabled')).toBeDefined()

    // Esc 键关闭弹窗
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(store.serviceDialogOpen).toBe(false)
  })

  it('支持中英文切换与基于 epoch 的断线重连快照同步', async () => {
    const snap1 = createEmptySnapshot()
    snap1.epoch = 1
    snap1.connState = 'connected'

    const bridge = createMockBridge(snap1)
    setRuntimeBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const store = useRuntimeStore()
    store.applySnapshot(snap1)

    const snap2 = { ...snap1, epoch: 2, resources: { ...snap1.resources, activeTasks: 1 } }
    bridge.snapshot = vi.fn(async () => snap2)
    await store.handleStatusEvent(snap2)
    expect(bridge.snapshot).toHaveBeenCalledTimes(1)
    expect(store.snapshot.epoch).toBe(2)

    const i18n = createDesktopI18n('zh-CN')
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/')
    await router.isReady()

    const wrapper = mount(App, {
      global: {
        plugins: [pinia, router, i18n]
      }
    })
    await flushPromises()
    expect(wrapper.text()).toContain('工作台')

    const langBtn = wrapper.get('button[aria-label="切换语言 / Switch Language"]')
    await langBtn.trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('Workbench')
  })

  it('AI 服务管理弹窗列出已加载(READY)模型：空闲/使用中、默认与用途且无租约术语，支持卸载与常驻切换', async () => {
    const snap = createEmptySnapshot()
    snap.connState = 'connected'
    snap.ownership = 'managed'
    snap.endpoint = 'http://127.0.0.1:9981'
    snap.keepModelsResident = false
    snap.resources.loadedModels = 3
    snap.models = [
      {
        id: 'kws-zipformer-zh-en-int8',
        version: '2025-12-20',
        provider: 'sherpa-onnx',
        task: 'kws',
        verification: 'unverified',
        capabilities: ['zh', 'en'],
        state: 'READY',
        refCount: 1
      },
      {
        id: 'sensevoice-int8',
        version: 'v1',
        provider: 'sherpa-onnx',
        task: 'asr',
        verification: 'verified',
        capabilities: [],
        state: 'READY',
        refCount: 0
      },
      {
        id: 'silero-vad',
        version: 'v4',
        provider: 'sherpa-onnx',
        task: 'vad',
        verification: 'verified',
        capabilities: [],
        state: 'loaded',
        refCount: 1
      },
      {
        id: 'kokoro-int8-multi-lang-v1_1',
        version: 'v1_1',
        provider: 'sherpa-onnx',
        task: 'tts',
        verification: 'verified',
        capabilities: [],
        state: 'ABSENT',
        refCount: 0
      }
    ]

    const bridge = createMockBridge(snap)
    setRuntimeBridge(bridge)
    // 真实目录决定“默认”回退标识；已选偏好优先（此处与目录默认同指 sensevoice）。
    const catalogItem = (patch: Record<string, unknown>) =>
      ({
        version: 'v1',
        provider: 'sherpa-onnx',
        verification: 'verified',
        capabilities: [],
        license: 'MIT',
        commercialUse: 'allowed',
        redistribution: 'restricted',
        archiveSizeBytes: 1000,
        refCount: 0,
        recommended: false,
        requiredForOnboarding: false,
        requiresLicenseConfirm: false,
        commercialWarning: false,
        abilityGroup: 'asr_vad',
        approvedForBasic: true,
        defaultForAbility: false,
        installedOnDisk: true,
        diskSizeBytes: 1000,
        downloadable: true,
        canLoad: false,
        canUnload: true,
        canDelete: false,
        leaseProtected: false,
        ...patch
      }) as never
    setModelsBridge({
      listCatalog: vi.fn(async () => [
        catalogItem({ id: 'sensevoice-int8', task: 'asr', state: 'READY', defaultForAbility: true }),
        catalogItem({ id: 'silero-vad', task: 'vad', state: 'loaded', refCount: 1 })
      ])
    } as never)

    const pinia = createPinia()
    setActivePinia(pinia)
    const store = useRuntimeStore()
    store.applySnapshot(snap)
    const prefStore = usePreferenceStore(pinia)
    prefStore.preferences = createDefaultPreferences()
    Object.assign(prefStore.preferences.audio, { asrModel: 'sensevoice-int8' })
    store.openServiceDialog()

    const wrapper = mount(ServiceControlDialog, {
      global: {
        plugins: [pinia, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    // 1. 已加载模型列表：READY 与 loaded，不列 ABSENT；全弹窗不出现租约术语。
    const loadedSection = wrapper.find('[data-testid="loaded-models-section"]')
    expect(loadedSection.exists()).toBe(true)
    expect(loadedSection.text()).toContain('已加载模型')
    expect(loadedSection.text()).toContain('sensevoice-int8')
    expect(loadedSection.text()).toContain('silero-vad')
    expect(loadedSection.text()).not.toContain('kokoro-int8-multi-lang-v1_1')
    expect(wrapper.text()).not.toContain('租约')

    // 2. 空闲/使用中状态、默认标识与用途。
    expect(wrapper.get('[data-testid="dialog-model-state-sensevoice-int8"]').text()).toBe('空闲')
    expect(wrapper.get('[data-testid="dialog-model-state-silero-vad"]').text()).toBe('使用中')
    expect(wrapper.get('[data-testid="dialog-model-default-sensevoice-int8"]').text()).toBe('默认')
    expect(wrapper.find('[data-testid="dialog-model-default-silero-vad"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="dialog-model-purpose-sensevoice-int8"]').text()).toContain('语音转写')
    expect(wrapper.get('[data-testid="dialog-model-purpose-silero-vad"]').text()).toContain('语音活动检测')

    expect(wrapper.get('[data-testid="dialog-model-purpose-kws-zipformer-zh-en-int8"]').text()).toBe('语音唤醒')
    expect(wrapper.get('[data-testid="dialog-model-state-kws-zipformer-zh-en-int8"]').text()).toBe('监听中')
    expect(wrapper.find('[data-testid="dialog-unload-model-kws-zipformer-zh-en-int8"]').exists()).toBe(false)

    // 3. 使用中的 silero-vad 卸载按钮禁用，空闲模型可卸载。
    expect((wrapper.find('[data-testid="dialog-unload-model-silero-vad"]').element as HTMLButtonElement).disabled).toBe(true)
    expect((wrapper.find('[data-testid="dialog-unload-model-sensevoice-int8"]').element as HTMLButtonElement).disabled).toBe(false)

    // 4. 切换保持常驻开关
    const keepToggle = wrapper.find('[data-testid="dialog-keep-resident-toggle"]')
    expect(keepToggle.exists()).toBe(true)
    await keepToggle.trigger('click')
    await flushPromises()
    expect(bridge.setKeepModelsResident).toHaveBeenCalledWith(true)
    setModelsBridge(wailsModelsBridge)
  })

  it('服务面板卸载冲突时显示错误而不误报释放成功', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const snap = createEmptySnapshot()
    snap.connState = 'connected'
    snap.ownership = 'managed'
    snap.models = [{ id: 'qwen', task: 'llm', state: 'READY', refCount: 0 } as never]
    setRuntimeBridge(createMockBridge(snap))
    const unloadModel = vi.fn().mockRejectedValue({ code: 'MODEL_IN_USE', message: '模型正在使用、加载或卸载，请稍后重试' })
    setModelsBridge({ listCatalog: vi.fn(async () => []), unloadModel } as never)
    const store = useRuntimeStore()
    store.applySnapshot(snap)
    store.openServiceDialog()
    const wrapper = mount(ServiceControlDialog, { global: { plugins: [pinia, createDesktopI18n('zh-CN')] } })
    try {
      await flushPromises()
      await wrapper.get('[data-testid="dialog-unload-model-qwen"]').trigger('click')
      await flushPromises()
      expect(unloadModel).toHaveBeenCalledOnce()
      expect(wrapper.text()).toContain('模型正在使用、加载或卸载，请稍后重试')
      expect(wrapper.find('[data-testid="dialog-unload-model-qwen"]').exists()).toBe(true)
    } finally {
      wrapper.unmount()
      setModelsBridge(wailsModelsBridge)
    }
  })

  it('D01 首页显示真实启用快捷键、真实模式与按应用覆盖，权限缺项时主操作解决权限', async () => {
    const snap = createEmptySnapshot()
    snap.connState = 'connected'
    snap.ownership = 'managed'
    setRuntimeBridge(createMockBridge(snap))

    const perm = (kind: string, granted: boolean) => ({
      kind: kind as never,
      state: granted ? ('granted' as const) : ('denied' as const),
      granted,
      canPrompt: false,
      description: '',
      settingsUrl: ''
    })
    const dictBridge: DictationBridge = {
      getState: vi.fn(),
      getConfig: vi.fn(async () => ({
        hotkey: { pttHotkey: 'RightOption', toggleHotkey: 'Option+Space', pttEnabled: true, toggleEnabled: false },
        textMode: 'fast',
        showHud: true,
        conflicts: [],
        permissions: {
          microphone: perm('microphone', false),
          accessibility: perm('accessibility', true),
          inputMonitoring: perm('input_monitoring', true),
          platform: 'darwin',
          checkedAt: '2026-12-13T00:00:00Z'
        },
        state: undefined as never
      })),
      checkHotkeyConflicts: vi.fn(async () => []),
      updateHotkey: vi.fn(),
      updateMode: vi.fn(async () => {}),
      startManual: vi.fn(async () => ({ taskId: 'x' })),
      stopManual: vi.fn(),
      cancel: vi.fn(async () => {}),
      copyLastResult: vi.fn(async () => ''),
      previewHud: vi.fn(),
      hideHudPreview: vi.fn(async () => {}),
      setShortcutCapture: vi.fn(async () => {}),
      onDictationState: vi.fn(() => () => {})
    }
    setDictationBridge(dictBridge)
    const prefBridge: PreferenceBridge = {
      getPreferences: vi.fn(),
      savePreferences: vi.fn(),
      listTerms: vi.fn(async () => []),
      upsertTerm: vi.fn(),
      deleteTerm: vi.fn(),
      toggleTerm: vi.fn(),
      getHistoryConfig: vi.fn(),
      setHistoryEnabled: vi.fn(),
      setHistoryRetention: vi.fn(),
      appendHistory: vi.fn(),
      searchHistory: vi.fn(async () => []),
      deleteHistoryItem: vi.fn(),
      clearHistory: vi.fn(),
      getPermissions: vi.fn(),
      openSystemPermissionSettings: vi.fn(async () => {})
    }
    setPreferenceBridge(prefBridge)
    const profileBridge: ProfileBridge = {
      listProfiles: vi.fn(async () => []),
      upsertProfile: vi.fn(),
      deleteProfile: vi.fn(async () => {}),
      toggleProfile: vi.fn(),
      resolveActiveTarget: vi.fn(async () => ({
        matched: true,
        appName: 'TextEdit',
        bundleId: 'com.apple.TextEdit',
        textMode: 'smart' as const,
        usesLlm: true
      }))
    }
    setProfileBridge(profileBridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    useRuntimeStore().applySnapshot(snap)
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/')
    await router.isReady()
    const wrapper = mount(HomePage, { global: { plugins: [pinia, router, createDesktopI18n('zh-CN')] } })
    await flushPromises()

    const summary = wrapper.get('[data-testid="home-shortcut-summary"]').text()
    expect(summary).toContain('右 Option')
    expect(summary).toContain('松开输入')
    const mode = wrapper.get('[data-testid="home-current-mode"]').text()
    expect(mode).toContain('快速纠错')
    expect(mode).toContain('文字处理')
    expect(mode).toContain('TextEdit')
    expect(mode).toContain('智能纠错')

    await wrapper.get('[data-testid="home-primary-action"]').trigger('click')
    await flushPromises()
    expect(prefBridge.openSystemPermissionSettings).toHaveBeenCalledWith('microphone')

    await wrapper.get('[data-testid="home-hotkey-action"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/dictation?tab=general&focus=shortcut')
  })

  it('D01 首页权限齐全时体验入口分流到页内试用且不触碰任何录音桥', async () => {
    const snap = createEmptySnapshot()
    snap.connState = 'connected'
    setRuntimeBridge(createMockBridge(snap))
    const perm = (kind: string) => ({
      kind: kind as never,
      state: 'granted' as const,
      granted: true,
      canPrompt: false,
      description: '',
      settingsUrl: ''
    })
    const dictBridge: DictationBridge = {
      getState: vi.fn(),
      getConfig: vi.fn(async () => ({
        hotkey: { pttHotkey: 'RightOption', toggleHotkey: 'Option+Space', pttEnabled: true, toggleEnabled: true },
        textMode: 'rewrite',
        showHud: true,
        conflicts: [],
        permissions: {
          microphone: perm('microphone'),
          accessibility: perm('accessibility'),
          inputMonitoring: perm('input_monitoring'),
          platform: 'darwin',
          checkedAt: '2026-12-13T00:00:00Z'
        },
        state: undefined as never
      })),
      checkHotkeyConflicts: vi.fn(async () => []),
      updateHotkey: vi.fn(),
      updateMode: vi.fn(async () => {}),
      startManual: vi.fn(async () => ({ taskId: 'x' })),
      stopManual: vi.fn(),
      cancel: vi.fn(async () => {}),
      copyLastResult: vi.fn(async () => ''),
      previewHud: vi.fn(),
      hideHudPreview: vi.fn(async () => {}),
      setShortcutCapture: vi.fn(async () => {}),
      onDictationState: vi.fn(() => () => {})
    }
    setDictationBridge(dictBridge)
    setProfileBridge({
      listProfiles: vi.fn(async () => []),
      upsertProfile: vi.fn(),
      deleteProfile: vi.fn(async () => {}),
      toggleProfile: vi.fn(),
      resolveActiveTarget: vi.fn(async () => ({
        matched: false,
        textMode: 'rewrite' as const,
        usesLlm: true
      }))
    })
    const pinia = createPinia()
    setActivePinia(pinia)
    useRuntimeStore().applySnapshot(snap)
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/')
    await router.isReady()
    const wrapper = mount(HomePage, { global: { plugins: [pinia, router, createDesktopI18n('zh-CN')] } })
    await flushPromises()
    expect(wrapper.get('[data-testid="home-current-mode"]').text()).toContain('文字处理')
    const status = () => wrapper.get('[data-testid="home-dictation-status"]').text()
    const asr = useRuntimeStore().snapshot.capabilities.asr
    const config = useDictationStore()
    expect(status()).not.toContain('已就绪')
    asr.status = 'available'
    asr.modelId = 'sensevoice-int8'
    config.textMode = 'fast'
    await flushPromises()
    expect(status()).not.toContain('已就绪')
    const runtime = useRuntimeStore()
    runtime.snapshot.ready = true
    runtime.snapshot.healthy = true
    await flushPromises()
    expect(status()).toContain('已就绪')

    const prefs = usePreferenceStore()
    const catalog = vi.fn().mockRejectedValueOnce(new Error('catalog unavailable'))
      .mockResolvedValueOnce([{ task: 'asr', id: 'absent-model', installedOnDisk: false, state: 'not_installed' }])
    setModelsBridge({ listCatalog: catalog } as never)
    try {
      prefs.preferences.audio.dictationModel = 'unverified-model'
      await flushPromises()
      expect(status()).not.toContain('已就绪')
      expect(wrapper.find('[data-testid="home-model-action"]').exists()).toBe(false)
      prefs.preferences.audio.dictationModel = 'absent-model'
      await flushPromises()
      expect(wrapper.find('[data-testid="home-model-action"]').exists()).toBe(true)
      runtime.snapshot.connState = 'disconnected'
      await flushPromises()
      expect(wrapper.find('[data-testid="home-model-action"]').exists()).toBe(false)
      prefs.preferences.audio.dictationModel = ''
      runtime.snapshot.connState = 'connected'
      await flushPromises()
      expect(status()).toContain('已就绪')
    } finally {
      setModelsBridge(wailsModelsBridge)
    }
    runtime.snapshot.capabilities.text.status = 'available'
    config.textMode = 'smart'
    await flushPromises()
    useRewriteStore().capabilities.llmStatus = 'missing'
    await flushPromises()
    expect(wrapper.find('[data-testid="home-model-action"]').exists()).toBe(true)
    config.textMode = 'raw'
    await flushPromises()
    expect(wrapper.find('[data-testid="home-model-action"]').exists()).toBe(false)
    expect(status()).toContain('已就绪')
    const permission = config.permissions!.accessibility
    permission.granted = false
    permission.state = 'unknown'
    await flushPromises()
    expect(status()).not.toContain('已就绪')
    expect(wrapper.find('[data-testid="home-permission-action"]').exists()).toBe(false)
    permission.state = 'denied'
    await flushPromises()
    expect(wrapper.find('[data-testid="home-permission-action"]').exists()).toBe(true)
    asr.status = 'error'
    await flushPromises()
    expect(wrapper.get('[data-testid="home-model-action"]').text()).toContain('查看模型')
    expect(wrapper.find('[data-testid="home-permission-action"]').exists()).toBe(false)
    asr.status = 'missing'
    await flushPromises()
    expect(wrapper.find('[data-testid="home-model-action"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="home-model-action"]').text()).toContain('安装语音模型')
    asr.status = 'available'
    await flushPromises()
    expect(wrapper.get('[data-testid="home-primary-action"]').text()).toContain('试说一句')
    await wrapper.get('[data-testid="home-primary-action"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/dictation?tab=general&focus=try')
    expect(dictBridge.startManual).not.toHaveBeenCalled()
  })

  it('D01 侧栏区分语音转写与语音输入并说明两个录音入口去向，能力按钮带具体名称', async () => {
    const pinia = createPinia()
    setActivePinia(pinia)
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/')
    await router.isReady()
    const nav = mount(SidebarNav, { global: { plugins: [pinia, router, createDesktopI18n('zh-CN')] } })
    expect(nav.text()).toContain('语音转写')
    expect(nav.text()).toContain('语音输入')
    expect(nav.text()).not.toContain('结果留在这里')
    expect(nav.text()).not.toContain('输入到其他应用的光标处')
    // 八个一级入口计数（工作台 5 + 管理 3），服务按钮不计入。
    const labels = nav.findAll('button').map((b) => b.text())
    expect(labels.filter((t) => ['首页', '语音转写', '语音朗读', '文本处理', '语音输入', '模型管理', '设置', '开发者中心'].some((k) => t.includes(k)))).toHaveLength(8)

    const cardWrapper = mount(HomePage, { global: { plugins: [pinia, router, createDesktopI18n('zh-CN')] } })
    const labelled = cardWrapper.findAll('button').filter((b) => (b.attributes('aria-label') ?? '').includes('语音转写'))
    expect(labelled.length).toBeGreaterThan(0)
  })

  it('D01 服务弹窗打开聚焦弹窗内、强制停止默认聚焦取消、Esc 返回触发点', async () => {
    const snap = createEmptySnapshot()
    snap.connState = 'connected'
    snap.ownership = 'managed'
    snap.resources.activeTasks = 2
    setRuntimeBridge(createMockBridge(snap))
    const pinia = createPinia()
    setActivePinia(pinia)
    const store = useRuntimeStore()
    store.applySnapshot(snap)
    store.openServiceDialog()

    const host = document.createElement('div')
    document.body.appendChild(host)
    const trigger = document.createElement('button')
    trigger.textContent = '打开服务'
    host.appendChild(trigger)
    trigger.focus()

    const wrapper = mount(ServiceControlDialog, {
      attachTo: host,
      global: { plugins: [pinia, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()
    expect(document.activeElement?.closest('[role="dialog"]')).toBeTruthy()

    const stopBtn = wrapper.findAll('button').find((b) => b.text().includes('停止服务'))
    await stopBtn?.trigger('click')
    await flushPromises()
    const cancelBtn = wrapper.get('[data-testid="cancel-force-stop-btn"]')
    expect(document.activeElement).toBe(cancelBtn.element)

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(store.serviceDialogOpen).toBe(false)
    expect(document.activeElement).toBe(trigger)
    wrapper.unmount()
    host.remove()
  })
})
