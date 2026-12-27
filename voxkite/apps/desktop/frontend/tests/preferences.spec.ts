import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import DictationPage from '@/pages/DictationPage.vue'
import SettingsPage from '@/pages/SettingsPage.vue'
import DictionaryTable from '@/components/DictionaryTable.vue'
import HistoryPanel from '@/components/HistoryPanel.vue'
import { routes } from '@/router'
import { createDesktopI18n } from '@/locales'
import { setPreferenceBridge, type PreferenceBridge } from '@/services/preferences'
import { setSpeechBridge, wailsSpeechBridge } from '@/services/speech'
import { setSynthesisBridge, wailsSynthesisBridge } from '@/services/synthesis'
import { setModelsBridge, wailsModelsBridge } from '@/services/models'
import type { ModelViewItem } from '@/types/models'
import { createEmptySnapshot, useRuntimeStore } from '@/stores/runtime'
import { useRewriteStore } from '@/stores/rewrite'
import {
  createDefaultHistoryConfig,
  createDefaultPreferences,
  normalizeRewriteProtection
} from '@/stores/preferences'
import type {
  HistoryConfig,
  HistoryItem,
  PermissionKind,
  PermissionSummary,
  Preferences,
  VocabularyTerm
} from '@/types/preferences'

function createMockPrefBridge(options?: { prefs?: Preferences }): PreferenceBridge {
  let prefs: Preferences = options?.prefs ? JSON.parse(JSON.stringify(options.prefs)) : createDefaultPreferences()
  let terms: VocabularyTerm[] = [
    {
      id: 'term-1',
      source: 'whisper kit',
      target: 'WhisperKit',
      scope: 'global',
      caseSensitive: false,
      enabled: true,
      note: 'SDK'
    }
  ]
  let histCfg: HistoryConfig = createDefaultHistoryConfig()
  let histItems: HistoryItem[] = []
  const perms: PermissionSummary = {
    microphone: {
      kind: 'microphone',
      state: 'granted',
      granted: true,
      canPrompt: false,
      description: '用于实时录音',
      settingsUrl: 'x-apple.systempreferences:com.apple.preference.security?Privacy_Microphone'
    },
    accessibility: {
      kind: 'accessibility',
      state: 'denied',
      granted: false,
      canPrompt: true,
      description: '用于跨应用文本投递',
      settingsUrl: 'x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility'
    },
    inputMonitoring: {
      kind: 'input_monitoring',
      state: 'not_determined',
      granted: false,
      canPrompt: true,
      description: '用于监听全局热键',
      settingsUrl: 'x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent'
    },
    platform: 'darwin/amd64',
    checkedAt: '2026-12-13T00:00:00Z'
  }

  return {
    getPreferences: vi.fn(async () => JSON.parse(JSON.stringify(prefs))),
    savePreferences: vi.fn(async (next: Preferences) => {
      prefs = {
        ...JSON.parse(JSON.stringify(next)),
        privacy: { saveAudio: false, telemetryEnabled: false, cloudSyncEnabled: false },
        updatedAt: '2026-12-13T01:00:00Z'
      }
      return prefs
    }),
    listTerms: vi.fn(async (query: string) => {
      const q = query.trim().toLowerCase()
      return terms.filter(
        (t) => !q || t.source.toLowerCase().includes(q) || t.target.toLowerCase().includes(q)
      )
    }),
    upsertTerm: vi.fn(async (term: VocabularyTerm) => {
      if (terms.some((t) => t.id !== term.id && t.source.toLowerCase() === term.source.toLowerCase())) {
        throw new Error('CONFLICT: 词条已存在')
      }
      if (term.id) {
        terms = terms.map((t) => (t.id === term.id ? { ...t, ...term } : t))
        return term
      }
      const created = { ...term, id: `term-${terms.length + 1}` }
      terms = [created, ...terms]
      return created
    }),
    deleteTerm: vi.fn(async (id: string) => {
      terms = terms.filter((t) => t.id !== id)
    }),
    toggleTerm: vi.fn(async (id: string, enabled: boolean) => {
      const target = terms.find((t) => t.id === id)
      if (!target) throw new Error('NOT_FOUND')
      target.enabled = enabled
      return { ...target }
    }),
    getHistoryConfig: vi.fn(async () => ({ ...histCfg })),
    setHistoryEnabled: vi.fn(async (enabled: boolean, clearExisting: boolean) => {
      histCfg = { ...histCfg, enabled }
      if (clearExisting) {
        histItems = []
      }
      if (enabled && histItems.length === 0) {
        histItems = [
          {
            id: 'hist-1',
            text: '部署 Voxkite 服务',
            mode: 'fast',
            source: 'dictation',
            status: 'completed',
            targetApp: 'Terminal',
            createdAt: '2026-12-13T02:00:00Z'
          }
        ]
      }
      return { ...histCfg }
    }),
    setHistoryRetention: vi.fn(async (retentionDays: number, maxEntries: number) => {
      histCfg = { ...histCfg, retentionDays, maxEntries }
      return { ...histCfg }
    }),
    appendHistory: vi.fn(async () => ({ saved: false, skipped: true, reason: 'history_disabled' })),
    searchHistory: vi.fn(async (query: string) => {
      const q = query.trim().toLowerCase()
      return histItems.filter((i) => !q || i.text.toLowerCase().includes(q))
    }),
    deleteHistoryItem: vi.fn(async (id: string) => {
      histItems = histItems.filter((i) => i.id !== id)
    }),
    clearHistory: vi.fn(async () => {
      histItems = []
    }),
    getPermissions: vi.fn(async () => perms),
    openSystemPermissionSettings: vi.fn(async (_kind: PermissionKind) => {})
  }
}

type SettingsTabId = 'general' | 'audio' | 'service' | 'privacy'

async function activateSettingsTab(
  wrapper: { get: (selector: string) => { trigger: (event: string) => Promise<void> } },
  tab: SettingsTabId
) {
  await wrapper.get(`[data-testid="settings-tab-${tab}"]`).trigger('click')
  await flushPromises()
}

function minimalRuntimeSnapshot(ownership: 'managed' | 'external'): ReturnType<typeof createEmptySnapshot> {
  return {
    ...createEmptySnapshot(),
    ownership,
    connState: 'connected',
    healthy: true
  }
}

async function mountSettingsForAudio(
  locale: 'zh-CN' | 'en',
  prefs: Preferences = createDefaultPreferences(),
  options?: { bridge?: PreferenceBridge; ownership?: 'managed' | 'external' }
) {
  const bridge = options?.bridge ?? createMockPrefBridge({ prefs })
  setPreferenceBridge(bridge)
  const pinia = createPinia()
  setActivePinia(pinia)
  const runtime = useRuntimeStore()
  runtime.applySnapshot(minimalRuntimeSnapshot(options?.ownership ?? 'managed'))
  const router = createRouter({ history: createMemoryHistory(), routes })
  await router.push('/settings')
  await router.isReady()
  const wrapper = mount(SettingsPage, {
    global: { plugins: [pinia, router, createDesktopI18n(locale)] }
  })
  await flushPromises()
  await activateSettingsTab(wrapper, 'audio')
  await flushPromises()
  return { bridge, runtime, wrapper }
}

describe('Voxkite Desktop V2 D09 (UI07/UI12/UI13)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('UI07 设置页加载真实权限、默认 Fast 与隐私边界，并支持保存与跳转系统设置', async () => {
    const bridge = createMockPrefBridge()
    setPreferenceBridge(bridge)

    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()

    const wrapper = mount(SettingsPage, {
      global: {
        plugins: [createPinia(), router, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    expect(wrapper.find('h1').text()).toBe('设置')
    await activateSettingsTab(wrapper, 'audio')
    expect((wrapper.get('[data-testid="select-text-mode"]').element as HTMLSelectElement).value).toBe('fast')

    await activateSettingsTab(wrapper, 'privacy')
    expect(wrapper.get('[data-testid="perm-state-microphone"]').text()).toBe('已允许')
    expect(wrapper.get('[data-testid="perm-state-accessibility"]').text()).toBe('未允许')
    expect(wrapper.get('[data-testid="perm-state-input_monitoring"]').text()).toBe('尚未请求')

    await wrapper.get('[data-testid="perm-open-accessibility"]').trigger('click')
    expect(bridge.openSystemPermissionSettings).toHaveBeenCalledWith('accessibility')

    await activateSettingsTab(wrapper, 'service')
    await wrapper.get('[data-testid="select-perf-profile"]').setValue('eco')
    await wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()

    expect(bridge.savePreferences).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="settings-saved-hint"]').exists()).toBe(true)
    await activateSettingsTab(wrapper, 'general')
    expect(wrapper.get('[data-testid="about-card"]').text()).toContain('当前版本需要手动更新。')
  })

  it('UI12 个人词典支持 CRUD、搜索、启停、64 runes 校验与冲突提示', async () => {
    const bridge = createMockPrefBridge()
    setPreferenceBridge(bridge)

    const wrapper = mount(DictionaryTable, {
      global: {
        plugins: [createPinia(), createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    expect(wrapper.text()).toContain('WhisperKit')
    expect(wrapper.text()).toContain('仅在识别后替换文字')

    // 停用现有词条
    await wrapper.get('[data-testid="dict-toggle-term-1"]').trigger('click')
    await flushPromises()
    expect(bridge.toggleTerm).toHaveBeenCalledWith('term-1', false)

    // 打开新增弹窗并测试空词校验
    await wrapper.get('[data-testid="dict-add-btn"]').trigger('click')
    await wrapper.get('[data-testid="dict-submit-btn"]').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="dict-form-error"]').text()).toContain('请填写常见误听和正确写法')

    // 测试超 64 runes 校验
    await wrapper.get('[data-testid="dict-input-target"]').setValue('A'.repeat(65))
    await wrapper.get('[data-testid="dict-input-source"]').setValue('aaa')
    await wrapper.get('[data-testid="dict-submit-btn"]').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-testid="dict-form-error"]').text()).toContain('64')

    // 正常新增词条
    await wrapper.get('[data-testid="dict-input-target"]').setValue('Kubernetes')
    await wrapper.get('[data-testid="dict-input-source"]').setValue('k8s')
    await wrapper.get('[data-testid="dict-submit-btn"]').trigger('submit')
    await flushPromises()
    expect(wrapper.find('[data-testid="dict-modal"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('Kubernetes')

    // 搜索过滤
    await wrapper.get('[data-testid="dict-search-input"]').setValue('k8s')
    await flushPromises()
    expect(wrapper.text()).toContain('Kubernetes')
    expect(wrapper.text()).not.toContain('WhisperKit')
  })

  it('UI13/UI13b 输入历史默认关闭，开启后支持搜索/删除/保留期与关闭时明确选择保留或清除', async () => {
    const bridge = createMockPrefBridge()
    setPreferenceBridge(bridge)

    const wrapper = mount(HistoryPanel, {
      global: {
        plugins: [createPinia(), createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    // 默认关闭态
    expect(wrapper.get('[data-testid="history-disabled-view"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('历史记录已关闭')

    // 开启本地历史
    await wrapper.get('[data-testid="history-enable-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="history-enabled-view"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('部署 Voxkite 服务')

    // 调整保留期限
    await wrapper.get('[data-testid="history-retention-select"]').setValue('7')
    await flushPromises()
    expect(bridge.setHistoryRetention).toHaveBeenCalledWith(7, 500)

    // 关闭历史时弹出明确选择：保留或清空
    await wrapper.get('[data-testid="history-toggle-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="history-disable-modal"]').exists()).toBe(true)

    await wrapper.get('[data-testid="history-disable-clear"]').trigger('click')
    await flushPromises()
    expect(bridge.setHistoryEnabled).toHaveBeenCalledWith(false, true)
    expect(wrapper.get('[data-testid="history-disabled-view"]').exists()).toBe(true)
  })

  it('设置页字体大小仅预览不提前提交，点击保存后才持久化（默认 17px）', async () => {
    const bridge = createMockPrefBridge()
    setPreferenceBridge(bridge)

    const router = createRouter({
      history: createMemoryHistory(),
      routes
    })
    await router.push('/settings')
    await router.isReady()

    const wrapper = mount(SettingsPage, {
      global: {
        plugins: [createPinia(), router, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    // 默认应应用 17px 舒适字号
    expect(document.documentElement.style.fontSize).toBe('17px')
    expect(wrapper.get('[data-testid="font-size-option-17"]').text()).toContain('舒适')

    // 切换为 20px：仅即时预览，绝不能提前提交整个草稿
    await wrapper.get('[data-testid="select-font-size"]').setValue('20')
    await flushPromises()
    expect(document.documentElement.style.fontSize).toBe('20px')
    expect(bridge.savePreferences).not.toHaveBeenCalled()

    // 点击统一保存后才持久化
    await wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.savePreferences).toHaveBeenLastCalledWith(
      expect.objectContaining({
        general: expect.objectContaining({ fontSize: 20 })
      })
    )

    // 18px 偏大字号：仍仅预览，不提前提交
    await wrapper.get('[data-testid="select-font-size"]').setValue('18')
    await flushPromises()
    expect(document.documentElement.style.fontSize).toBe('18px')
    expect(wrapper.get('[data-testid="font-size-option-18"]').text()).toContain('偏大')
    expect(bridge.savePreferences).toHaveBeenCalledTimes(1)

    // 切换为 16px 标准字号：仍仅预览
    await wrapper.get('[data-testid="select-font-size"]').setValue('16')
    await flushPromises()
    expect(document.documentElement.style.fontSize).toBe('16px')
    expect(bridge.savePreferences).toHaveBeenCalledTimes(1)
  })

  it('设置页支持切换模型保持常驻策略并持久化', async () => {
    const bridge = createMockPrefBridge()
    setPreferenceBridge(bridge)

    const router = createRouter({
      history: createMemoryHistory(),
      routes
    })
    await router.push('/settings')
    await router.isReady()

    const wrapper = mount(SettingsPage, {
      global: {
        plugins: [createPinia(), router, createDesktopI18n('zh-CN')]
      }
    })
    await flushPromises()

    await activateSettingsTab(wrapper, 'service')
    const toggle = wrapper.get('[data-testid="toggle-keep-resident"]')
    expect((toggle.element as HTMLInputElement).checked).toBe(false)
    await toggle.setValue(true)
    await wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()

    expect(bridge.savePreferences).toHaveBeenLastCalledWith(
      expect.objectContaining({
        general: expect.objectContaining({ keepModelsResident: true })
      })
    )
  })

  it('B8 统一取消/保存：外观与字段只改草稿，取消恢复预览，保存只提交一次', async () => {
    const bridge = createMockPrefBridge()
    setPreferenceBridge(bridge)
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    // 语言仅预览（切换 i18n），字号仅预览，空闲秒数仅改草稿：均不得自动保存。
    await wrapper.get('[data-testid="select-language"]').setValue('en')
    await wrapper.get('[data-testid="select-font-size"]').setValue('20')
    await activateSettingsTab(wrapper, 'service')
    await wrapper.get('[data-testid="input-idle-seconds"]').setValue('120')
    await flushPromises()
    expect(document.documentElement.style.fontSize).toBe('20px')
    expect(bridge.savePreferences).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="settings-unsaved-hint"]').exists()).toBe(true)

    // 统一取消：草稿与预览一并恢复基线。
    await wrapper.get('[data-testid="settings-cancel-btn"]').trigger('click')
    await flushPromises()
    await activateSettingsTab(wrapper, 'service')
    expect((wrapper.get('[data-testid="input-idle-seconds"]').element as HTMLInputElement).value).toBe('300')
    await activateSettingsTab(wrapper, 'general')
    expect((wrapper.get('[data-testid="select-language"]').element as HTMLSelectElement).value).toBe('zh-CN')
    expect(document.documentElement.style.fontSize).toBe('17px')
    expect(bridge.savePreferences).not.toHaveBeenCalled()

    // 改草稿后统一保存只提交一次。
    await activateSettingsTab(wrapper, 'service')
    const gate = wrapper.get('[data-testid="toggle-restrict-models"]')
    expect((gate.element as HTMLInputElement).checked).toBe(false)
    await gate.setValue(true)
    await wrapper.get('[data-testid="input-idle-seconds"]').setValue('120')
    await wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.savePreferences).toHaveBeenCalledTimes(1)
    expect(bridge.savePreferences).toHaveBeenCalledWith(
      expect.objectContaining({ performance: expect.objectContaining({ idleUnloadSeconds: 120, restrictModelStartup: true }) })
    )
  })

  it('B8 离开提醒：有未保存更改时跳转语音输入页先确认，Esc 可留在设置页', async () => {
    const bridge = createMockPrefBridge()
    setPreferenceBridge(bridge)
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    await activateSettingsTab(wrapper, 'service')
    await wrapper.get('[data-testid="input-idle-seconds"]').setValue('120')
    // 切页签本身不触发离开提醒、不保存、不重置草稿。
    await activateSettingsTab(wrapper, 'privacy')
    await flushPromises()
    expect(wrapper.find('[data-testid="settings-leave-modal"]').exists()).toBe(false)
    expect(bridge.savePreferences).not.toHaveBeenCalled()

    await wrapper.get('[data-testid="settings-goto-dictionary-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="settings-leave-modal"]').exists()).toBe(true)
    expect(router.currentRoute.value.path).toBe('/settings')

    // Esc 关闭提醒并留在本页，草稿保留。
    await wrapper.get('[data-testid="settings-leave-modal"]').trigger('keydown.esc')
    await flushPromises()
    expect(wrapper.find('[data-testid="settings-leave-modal"]').exists()).toBe(false)
    await activateSettingsTab(wrapper, 'service')
    expect((wrapper.get('[data-testid="input-idle-seconds"]').element as HTMLInputElement).value).toBe('120')

    // 再次跳转并确认放弃更改（唯一词典深链准确落点）。
    await activateSettingsTab(wrapper, 'privacy')
    await wrapper.get('[data-testid="settings-goto-dictionary-btn"]').trigger('click')
    await wrapper.get('[data-testid="settings-leave-confirm"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/dictation?tab=dictionary')
  })

  it('B8 单一编辑入口：设置页不再内嵌词典/历史，只跳转到语音输入页', async () => {
    const bridge = createMockPrefBridge()
    setPreferenceBridge(bridge)
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="tab-dictionary"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="tab-history"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="dictionary-panel"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="history-panel"]').exists()).toBe(false)
    // 顶部通用入口已删除；词典/历史各保留唯一准确深链，不重复。
    expect(wrapper.find('[data-testid="settings-goto-dictation-btn"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('前往语音输入页')
    await activateSettingsTab(wrapper, 'privacy')
    expect(wrapper.findAll('[data-testid="goto-history-btn"]')).toHaveLength(1)
    expect(wrapper.findAll('[data-testid="settings-goto-dictionary-btn"]')).toHaveLength(1)
    expect(wrapper.find('[data-testid="settings-goto-history-entry-btn"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('语音输入')
  })

  it.each(['dictionary', 'history'])('设置直接打开语音输入 %s 页签', async (tab) => {
    setPreferenceBridge(createMockPrefBridge())
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    const global = { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
    const wrapper = mount(SettingsPage, { global })
    await flushPromises()
    await activateSettingsTab(wrapper, 'privacy')
    const entry = tab === 'dictionary' ? 'settings-goto-dictionary-btn' : 'goto-history-btn'
    await wrapper.get(`[data-testid="${entry}"]`).trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/dictation?tab=' + tab)
    wrapper.unmount()
    const page = mount(DictationPage, { global })
    await flushPromises()
    expect(page.get(`[data-testid="tab-${tab}"]`).attributes('aria-selected')).toBe('true')
    page.unmount()
  })

  it('性能 profile 与外部服务待应用状态必须如实显示，不假生效', async () => {
    const bridge = createMockPrefBridge()
    setPreferenceBridge(bridge)
    const pinia = createPinia()
    const runtime = useRuntimeStore(pinia)
    runtime.applySnapshot({ ...createEmptySnapshot(), ownership: 'external', connState: 'connected' })
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [pinia, router, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    await activateSettingsTab(wrapper, 'service')
    expect(wrapper.get('[data-testid="settings-profile-note"]').text()).toContain('仅保存')
    expect(wrapper.get('[data-testid="settings-performance-pending"]').text()).toContain('外部')
    expect(wrapper.find('[data-testid="settings-applied-timeout"]').exists()).toBe(false)
    runtime.applySnapshot({ ...createEmptySnapshot(), ownership: 'managed', connState: 'connected', managedIdleTimeout: '120s' })
    await flushPromises()
    await wrapper.get('[data-testid="input-idle-seconds"]').setValue('180')
    expect(wrapper.get('[data-testid="settings-applied-timeout"]').text()).toContain('120s')
  })

  it('真实设备枚举进入设置，保存与重启应用选择，拔出回默认并提示', async () => {
    const savedPrefs = createDefaultPreferences()
    savedPrefs.audio.inputDeviceId = 'mic-usb'
    savedPrefs.audio.outputDeviceId = 'spk-usb'
    const bridge = createMockPrefBridge({ prefs: savedPrefs })
    setPreferenceBridge(bridge)

    const selectInputDevice = vi.fn(async (_id: string) => {})
    const selectOutputDevice = vi.fn(async (_id: string) => {})
    setSpeechBridge({
      ...wailsSpeechBridge,
      listInputDevices: vi.fn(async () => [
        { id: 'mic-builtin', name: 'Built-in Microphone', isDefault: true },
        { id: 'mic-usb', name: 'USB Microphone', isDefault: false }
      ]),
      selectInputDevice
    } as never)
    setSynthesisBridge({
      ...wailsSynthesisBridge,
      listOutputDevices: vi.fn(async () => [
        { id: 'spk-builtin', name: 'Built-in Speakers', isDefault: true },
        { id: 'spk-usb', name: 'USB Speakers', isDefault: false }
      ]),
      selectOutputDevice
    } as never)
    try {
      const router = createRouter({ history: createMemoryHistory(), routes })
      await router.push('/settings')
      await router.isReady()
      const wrapper = mount(SettingsPage, {
        global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
      })
      await flushPromises()

      await activateSettingsTab(wrapper, 'audio')
      const inputSelect = wrapper.get('[data-testid="select-input-device"]') as never as { element: HTMLSelectElement }
      const outputSelect = wrapper.get('[data-testid="select-output-device"]') as never as { element: HTMLSelectElement }
      expect(Array.from(inputSelect.element.options).map((o) => o.value)).toContain('mic-usb')
      expect(Array.from(outputSelect.element.options).map((o) => o.value)).toContain('spk-usb')
      expect(inputSelect.element.value).toBe('mic-usb')
      expect(outputSelect.element.value).toBe('spk-usb')
      // 启动/打开设置时已应用已保存选择（重启使用选择）。
      expect(selectInputDevice).toHaveBeenCalledWith('mic-usb')
      expect(selectOutputDevice).toHaveBeenCalledWith('spk-usb')

      selectInputDevice.mockClear()
      selectOutputDevice.mockClear()
      // 用户改选输入设备后统一保存：偏好落盘且后端选择随之切换。
      await wrapper.get('[data-testid="select-input-device"]').setValue('mic-builtin')
      await wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
      await flushPromises()
      expect(bridge.savePreferences).toHaveBeenCalledWith(
        expect.objectContaining({ audio: expect.objectContaining({ inputDeviceId: 'mic-builtin' }) })
      )
      expect(selectInputDevice).toHaveBeenCalledWith('mic-builtin')
      expect(selectOutputDevice).toHaveBeenCalledWith('spk-usb')
    } finally {
      setSpeechBridge(wailsSpeechBridge)
      setSynthesisBridge(wailsSynthesisBridge)
    }
  })

  it('已保存设备被拔出时回到系统默认并显示提示，重新枚举后可选新设备', async () => {
    const savedPrefs = createDefaultPreferences()
    savedPrefs.audio.inputDeviceId = 'mic-gone'
    savedPrefs.audio.outputDeviceId = 'spk-gone'
    const bridge = createMockPrefBridge({ prefs: savedPrefs })
    setPreferenceBridge(bridge)

    const selectInputDevice = vi.fn(async (_id: string) => {})
    const selectOutputDevice = vi.fn(async (_id: string) => {})
    setSpeechBridge({
      ...wailsSpeechBridge,
      listInputDevices: vi.fn(async () => [{ id: 'mic-new', name: 'New Microphone', isDefault: true }]),
      selectInputDevice
    } as never)
    setSynthesisBridge({
      ...wailsSynthesisBridge,
      listOutputDevices: vi.fn(async () => [{ id: 'spk-new', name: 'New Speakers', isDefault: true }]),
      selectOutputDevice
    } as never)
    try {
      const router = createRouter({ history: createMemoryHistory(), routes })
      await router.push('/settings')
      await router.isReady()
      const wrapper = mount(SettingsPage, {
        global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
      })
      await flushPromises()

      await activateSettingsTab(wrapper, 'audio')
      const inputSelect = wrapper.get('[data-testid="select-input-device"]') as never as { element: HTMLSelectElement }
      expect(inputSelect.element.value).toBe('')
      expect(wrapper.get('[data-testid="settings-device-notice"]').text()).toContain('已断开')
      expect(selectInputDevice).toHaveBeenCalledWith('')
      expect(selectOutputDevice).toHaveBeenCalledWith('')
    } finally {
      setSpeechBridge(wailsSpeechBridge)
      setSynthesisBridge(wailsSynthesisBridge)
    }
  })

  it('B8/C 设置页沿用工作区宽度与单列分组白卡：每行统一标签/短说明/右侧控件列，语言与外观各一行且无嵌套灰卡', async () => {
    setPreferenceBridge(createMockPrefBridge())
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    const groups = wrapper.get('[data-testid="settings-groups"]')
    expect(groups.classes()).toContain('w-full')
    expect(groups.classes().some((c) => c.startsWith('max-w-'))).toBe(false)
    // 不再等高双列宫格，也不再嵌套灰底小卡/灰底提示框（逐页签核验当前面板）
    expect(groups.html()).not.toContain('lg:grid-cols-2')
    expect(groups.html()).not.toContain('sm:grid-cols-2')
    expect(groups.html()).not.toContain('bg-[var(--bg)]/50')
    expect(groups.html()).not.toContain('bg-[var(--bg)] px-3')

    const switchIdsByTab: Record<SettingsTabId, string[]> = {
      general: ['toggle-hide-tray', 'toggle-keep-daemon'],
      audio: ['toggle-auto-gain'],
      service: ['toggle-restrict-models', 'toggle-idle-unload', 'toggle-keep-resident'],
      privacy: []
    }
    const fieldIdsByTab: Record<SettingsTabId, string[]> = {
      general: ['select-language', 'select-font-size'],
      audio: ['select-input-device', 'select-output-device', 'select-text-mode'],
      service: ['select-perf-profile', 'input-idle-seconds'],
      privacy: []
    }
    let totalGroups = 0
    let totalRows = 0
    const ownClassChunks: string[] = []
    for (const tab of ['general', 'audio', 'service', 'privacy'] as SettingsTabId[]) {
      await activateSettingsTab(wrapper, tab)
      const currentGroups = wrapper.get('[data-testid="settings-groups"]')
      expect(currentGroups.get(`[data-testid="settings-panel-${tab}"]`).exists()).toBe(true)
      totalGroups += currentGroups.findAll('.settings-group').length
      const rows = currentGroups.findAll('.settings-row')
      totalRows += rows.length
      for (const row of rows) {
        expect(row.findAll('.settings-control').length).toBe(1)
      }
      ownClassChunks.push(
        Array.from(currentGroups.element.querySelectorAll('*'))
          .filter((el) => !(el as Element).closest('[role="status"]'))
          .map((el) => (el as Element).getAttribute('class') ?? '')
          .join(' ')
      )
      for (const id of switchIdsByTab[tab]) {
        const el = wrapper.get(`[data-testid="${id}"]`).element as HTMLInputElement
        expect(el.tagName).toBe('INPUT')
        expect(el.type).toBe('checkbox')
        expect(el.classList.contains('settings-switch')).toBe(true)
        expect(el.tabIndex).toBeGreaterThanOrEqual(0)
        expect(el.closest('label')).not.toBeNull()
      }
      for (const id of fieldIdsByTab[tab]) {
        expect(wrapper.get(`[data-testid="${id}"]`).classes()).toContain('settings-field')
        expect(wrapper.get(`[data-testid="${id}"]`).classes()).toContain('v-text-body')
      }
    }
    expect(totalGroups).toBeGreaterThanOrEqual(7)
    expect(totalRows).toBeGreaterThanOrEqual(18)

    await activateSettingsTab(wrapper, 'general')
    // 主题有自己的即时应用入口，不把其他设置的草稿标为脏。
    expect(wrapper.get('[data-testid="appearance-picker"]').findAll('input[type="radio"]')).toHaveLength(3)
    await wrapper.get('[data-testid="appearance-dark"]').setValue(true)
    expect(document.documentElement.dataset.theme).toBe('dark')
    expect(wrapper.get('[data-testid="settings-save-btn"]').attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="appearance-system"]').setValue(true)

    await activateSettingsTab(wrapper, 'audio')
    // 音频标题只出现一次，刷新按钮位于同一组头尾端
    expect(wrapper.get('[data-testid="settings-groups"]').text().split('音频默认偏好').length - 1).toBe(1)
    const refreshHead = wrapper.get('[data-testid="settings-refresh-devices-btn"]').element.closest('.settings-group-head')
    expect(refreshHead).not.toBeNull()
    expect(refreshHead?.textContent).toContain('音频默认偏好')

    // 相对字号：全页不得局部缩小字号，统一标题/正文/说明三档（共享 StatusIndicator 子树除外），
    // 按钮统一经 settings-btn 作用域样式取正文字号，页签取 v-text-body。
    const ownClasses = ownClassChunks.join(' ')
    expect(ownClasses).not.toContain('text-xs')
    expect(ownClasses).not.toContain('text-sm')
    expect(ownClasses).not.toContain('text-base')
    expect(ownClasses).not.toContain('!text-xs')
    expect(ownClasses).not.toContain('text-[11px]')
    for (const tabEl of wrapper.findAll('[role="tab"]')) {
      expect(tabEl.classes()).toContain('v-text-body')
      expect(tabEl.classes()).toContain('settings-tab')
    }
    expect(wrapper.get('[data-testid="settings-save-btn"]').classes()).toContain('settings-btn')
    expect(wrapper.get('[data-testid="settings-cancel-btn"]').classes()).toContain('settings-btn')
  })

  it('B8/C 模式短名加行下解释，性能/隐私与风险提示说清且不丢失', async () => {
    setPreferenceBridge(createMockPrefBridge())
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    await activateSettingsTab(wrapper, 'audio')
    const modeSelect = wrapper.get('[data-testid="select-text-mode"]').element as HTMLSelectElement
    expect(Array.from(modeSelect.options).map((o) => o.textContent?.trim())).toEqual([
      '快速纠错',
      '保留原文',
      '智能纠错',
      '智能润色'
    ])
    expect(wrapper.get('[data-testid="settings-text-mode-desc"]').text()).toContain('本地规则')
    await wrapper.get('[data-testid="select-text-mode"]').setValue('smart')
    await flushPromises()
    expect(wrapper.get('[data-testid="settings-text-mode-desc"]').text()).toContain('本地文本模型')

    await activateSettingsTab(wrapper, 'service')
    const profileNote = wrapper.get('[data-testid="settings-profile-note"]').text()
    expect(profileNote).toContain('仅保存')
    expect(profileNote).toContain('常驻优先')
    await activateSettingsTab(wrapper, 'privacy')
    expect(wrapper.text()).toContain('访问令牌')
    expect(wrapper.text()).toContain('日志')
    expect(wrapper.get('[data-testid="settings-permission-note"]').text()).toContain('重新打开')
    // 隐私边界仍只读展示
    expect(wrapper.text()).toContain('不保存')
    expect(wrapper.text()).toContain('已关闭')
  })

  it('B8/C 英文长名称下控件整行换位不横溢，顶部保存/取消与全部入口保留', async () => {
    setPreferenceBridge(createMockPrefBridge())
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [createPinia(), router, createDesktopI18n('en')] }
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="about-card"]').text()).not.toMatch(/P1|Kite-Updater|不假装/)
    expect(wrapper.get('[data-testid="settings-save-btn"]').element.closest(".sticky")).not.toBeNull()
    // 保存/取消唯一一处位于 PageHeader actions（sticky 页签头内），四页签切换时始终可见
    expect(wrapper.findAll('[data-testid="settings-save-btn"]')).toHaveLength(1)
    expect(wrapper.findAll('[data-testid="settings-cancel-btn"]')).toHaveLength(1)
    expect(wrapper.get('[data-testid="settings-save-btn"]').element.closest('header')).not.toBeNull()
    expect(wrapper.get('[data-testid="settings-cancel-btn"]').element.closest('header')).not.toBeNull()
    expect(wrapper.get('[data-testid="settings-save-btn"]').element.closest('[data-testid="settings-sticky-header"]')).not.toBeNull()
    expect(wrapper.get('[data-testid="settings-sticky-header"]').get('[role="tablist"]').exists()).toBe(true)

    // 既有 testid 与入口全部保留（含外观预览、权限深链、设备、词典/历史唯一深链）；重复历史入口已删除
    const idsByTab: Record<SettingsTabId, string[]> = {
      general: ['select-language', 'select-font-size', 'toggle-hide-tray', 'toggle-keep-daemon', 'about-card'],
      audio: ['settings-refresh-devices-btn', 'select-input-device', 'select-output-device', 'select-text-mode', 'toggle-auto-gain'],
      service: [
        'settings-goto-models-btn',
        'select-perf-profile',
        'toggle-idle-unload',
        'input-idle-seconds',
        'toggle-keep-resident',
        'settings-manage-service-btn',
        'settings-developer-btn'
      ],
      privacy: [
        'goto-history-btn',
        'refresh-permissions-btn',
        'settings-goto-dictionary-btn',
        'perm-open-microphone',
        'perm-open-accessibility',
        'perm-open-input_monitoring'
      ]
    }
    for (const tab of ['general', 'audio', 'service', 'privacy'] as SettingsTabId[]) {
      await activateSettingsTab(wrapper, tab)
      const groups = wrapper.get('[data-testid="settings-groups"]')
      for (const id of idsByTab[tab]) {
        expect(wrapper.find(`[data-testid="${id}"]`).exists()).toBe(true)
      }
      for (const row of groups.findAll('.settings-row')) {
        expect(row.classes()).toContain('settings-row')
      }
      expect(groups.html()).not.toContain('!py-1')
    }
    expect(wrapper.find('[data-testid="settings-goto-history-entry-btn"]').exists()).toBe(false)

    await activateSettingsTab(wrapper, 'audio')
    expect(wrapper.get('[data-testid="settings-refresh-devices-btn"]').text().trim().length).toBeGreaterThan(0)
  })

  it('D09 四页签顺序与 ARIA：通用/音频/服务与性能/隐私与权限，漫游 tabindex 与面板关联', async () => {
    setPreferenceBridge(createMockPrefBridge())
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    const tabs = wrapper.findAll('[role="tab"]')
    expect(tabs.map((t) => t.text().trim())).toEqual(['通用', '音频', '服务与性能', '隐私与权限'])
    expect(wrapper.get('[role="tablist"]').attributes('aria-label')).toContain('设置')
    expect(tabs[0].attributes('aria-selected')).toBe('true')
    expect(tabs[0].attributes('tabindex')).toBe('0')
    for (const t of tabs.slice(1)) {
      expect(t.attributes('aria-selected')).toBe('false')
      expect(t.attributes('tabindex')).toBe('-1')
    }
    for (const t of tabs) {
      expect(t.attributes('aria-controls')).toBe(`settings-panel-${t.attributes('data-testid')?.replace('settings-tab-', '')}`)
    }
    const panel = wrapper.get('[data-testid="settings-panel-general"]')
    expect(panel.attributes('role')).toBe('tabpanel')
    expect(panel.attributes('aria-labelledby')).toBe('settings-tab-general')
    expect(wrapper.find('[data-testid="settings-panel-audio"]').exists()).toBe(false)
    // 关于在通用页签末尾；模型目录只在服务页签，词典/历史深链只在隐私页签
    expect(wrapper.get('[data-testid="about-card"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="settings-goto-models-btn"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="goto-history-btn"]').exists()).toBe(false)
  })

  it('D09 sticky 顶部不透明且不遮挡：保存/取消与页签同处页面的流内 sticky 头，无顶部语音输入入口', async () => {
    setPreferenceBridge(createMockPrefBridge())
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    const sticky = wrapper.get('[data-testid="settings-sticky-header"]')
    expect(sticky.classes()).toContain('sticky')
    expect(sticky.classes()).toContain('top-0')
    expect(sticky.classes()).toContain('bg-[var(--bg)]')
    expect(sticky.classes()).not.toContain('fixed')
    expect(sticky.classes()).not.toContain('absolute')
    expect(sticky.get('[data-testid="settings-save-btn"]').exists()).toBe(true)
    expect(sticky.get('[data-testid="settings-cancel-btn"]').exists()).toBe(true)
    expect(sticky.get('[role="tablist"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="settings-goto-dictation-btn"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('前往语音输入页')
  })

  it('D09 切页保留同一草稿与预览、不保存不触发离开，点击后焦点从组首开始', async () => {
    const bridge = createMockPrefBridge()
    setPreferenceBridge(bridge)
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const host = document.createElement('main')
    document.body.appendChild(host)
    const wrapper = mount(SettingsPage, {
      attachTo: host,
      global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
    })
    try {
      await flushPromises()
      await wrapper.get('[data-testid="select-font-size"]').setValue('20')
      await activateSettingsTab(wrapper, 'service')
      await wrapper.get('[data-testid="input-idle-seconds"]').setValue('120')
      await flushPromises()

      host.scrollTop = 420
      await activateSettingsTab(wrapper, 'audio')
      expect(host.scrollTop).toBe(0)
      expect(bridge.savePreferences).not.toHaveBeenCalled()
      expect(wrapper.find('[data-testid="settings-leave-modal"]').exists()).toBe(false)
      expect(document.documentElement.style.fontSize).toBe('20px')
      // 点击切页后焦点落在新页签组首标题
      expect(document.activeElement?.textContent).toContain('音频默认偏好')

      await activateSettingsTab(wrapper, 'service')
      expect((wrapper.get('[data-testid="input-idle-seconds"]').element as HTMLInputElement).value).toBe('120')
      await activateSettingsTab(wrapper, 'general')
      expect((wrapper.get('[data-testid="select-font-size"]').element as HTMLSelectElement).value).toBe('20')
      expect(document.documentElement.style.fontSize).toBe('20px')
    } finally {
      wrapper.unmount()
      host.remove()
    }
  })

  it('D09 页签键盘：左右/Home/End 切换且焦点跟随选中页签', async () => {
    setPreferenceBridge(createMockPrefBridge())
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const host = document.createElement('div')
    document.body.appendChild(host)
    const wrapper = mount(SettingsPage, {
      attachTo: host,
      global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
    })
    try {
      await flushPromises()
      const tabOf = (id: SettingsTabId) => wrapper.get(`[data-testid="settings-tab-${id}"]`)

      await tabOf('general').trigger('keydown', { key: 'ArrowRight' })
      await flushPromises()
      expect(tabOf('audio').attributes('aria-selected')).toBe('true')
      expect(document.activeElement).toBe(tabOf('audio').element)
      expect(wrapper.find('[data-testid="settings-panel-audio"]').exists()).toBe(true)

      await tabOf('audio').trigger('keydown', { key: 'ArrowLeft' })
      await flushPromises()
      expect(tabOf('general').attributes('aria-selected')).toBe('true')
      expect(document.activeElement).toBe(tabOf('general').element)

      await tabOf('general').trigger('keydown', { key: 'End' })
      await flushPromises()
      expect(tabOf('privacy').attributes('aria-selected')).toBe('true')
      expect(document.activeElement).toBe(tabOf('privacy').element)

      await tabOf('privacy').trigger('keydown', { key: 'Home' })
      await flushPromises()
      expect(tabOf('general').attributes('aria-selected')).toBe('true')

      await tabOf('general').trigger('keydown', { key: 'ArrowLeft' })
      await flushPromises()
      expect(tabOf('privacy').attributes('aria-selected')).toBe('true')
      expect(document.activeElement).toBe(tabOf('privacy').element)
    } finally {
      wrapper.unmount()
      host.remove()
    }
  })

  it('D09 跨页取消全量复原：通用预览、音频与性能草稿一并回基线且不提交', async () => {
    const bridge = createMockPrefBridge()
    setPreferenceBridge(bridge)
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    await wrapper.get('[data-testid="select-font-size"]').setValue('20')
    await activateSettingsTab(wrapper, 'audio')
    await wrapper.get('[data-testid="toggle-auto-gain"]').setValue(true)
    await activateSettingsTab(wrapper, 'service')
    await wrapper.get('[data-testid="input-idle-seconds"]').setValue('120')
    await wrapper.get('[data-testid="settings-cancel-btn"]').trigger('click')
    await flushPromises()

    expect(bridge.savePreferences).not.toHaveBeenCalled()
    expect(document.documentElement.style.fontSize).toBe('17px')
    await activateSettingsTab(wrapper, 'audio')
    expect((wrapper.get('[data-testid="toggle-auto-gain"]').element as HTMLInputElement).checked).toBe(false)
    await activateSettingsTab(wrapper, 'service')
    expect((wrapper.get('[data-testid="input-idle-seconds"]').element as HTMLInputElement).value).toBe('300')
    await activateSettingsTab(wrapper, 'general')
    expect((wrapper.get('[data-testid="select-font-size"]').element as HTMLSelectElement).value).toBe('17')
  })

  it('D09 跨页校验错误定位：空闲秒数为负时保存被拦、切到服务页并聚焦错误字段', async () => {
    const bridge = createMockPrefBridge()
    setPreferenceBridge(bridge)
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const host = document.createElement('div')
    document.body.appendChild(host)
    const wrapper = mount(SettingsPage, {
      attachTo: host,
      global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
    })
    try {
      await flushPromises()
      await activateSettingsTab(wrapper, 'service')
      await wrapper.get('[data-testid="input-idle-seconds"]').setValue('-5')
      await activateSettingsTab(wrapper, 'general')
      await wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
      await flushPromises()

      expect(bridge.savePreferences).not.toHaveBeenCalled()
      expect(wrapper.find('[data-testid="settings-panel-service"]').exists()).toBe(true)
      expect(wrapper.get('[data-testid="settings-idle-seconds-error"]').text()).toContain('负数')
      const input = wrapper.get('[data-testid="input-idle-seconds"]')
      expect(input.attributes('aria-invalid')).toBe('true')
      expect(input.attributes('aria-describedby')).toBe('settings-idle-seconds-error')
      expect(document.activeElement).toBe(input.element)

      await input.setValue('120')
      await flushPromises()
      expect(wrapper.find('[data-testid="settings-idle-seconds-error"]').exists()).toBe(false)
      expect(input.attributes('aria-invalid')).toBeUndefined()
    } finally {
      wrapper.unmount()
      host.remove()
    }
  })

  it('D09 保存失败保留草稿、错误在各页签可见并可直接重试成功', async () => {
    const bridge = createMockPrefBridge()
    setPreferenceBridge(bridge)
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [createPinia(), router, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()

    await activateSettingsTab(wrapper, 'service')
    await wrapper.get('[data-testid="input-idle-seconds"]').setValue('120')
    ;(bridge.savePreferences as unknown as { mockRejectedValueOnce: (e: Error) => void }).mockRejectedValueOnce(
      new Error('BUSY: 服务忙时拒绝停机')
    )
    await wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="settings-error"]').text()).toContain('BUSY')
    await activateSettingsTab(wrapper, 'general')
    expect(wrapper.find('[data-testid="settings-error"]').exists()).toBe(true)
    await activateSettingsTab(wrapper, 'service')
    expect((wrapper.get('[data-testid="input-idle-seconds"]').element as HTMLInputElement).value).toBe('120')

    await wrapper.get('[data-testid="settings-error"] button').trigger('click')
    await flushPromises()
    expect(bridge.savePreferences).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[data-testid="settings-saved-hint"]').exists()).toBe(true)
  })

  it('D09 音频四默认模型：真实目录筛已安装排禁用、流式隔离、保留离线缺失已选、文本仅服务支持时可用并统一保存', async () => {
    const savedPrefs = createDefaultPreferences()
    Object.assign(savedPrefs.audio, {
      asrModel: 'sensevoice-int8',
      ttsModel: 'offline-tts-missing',
      llmModel: 'qwen3-0.6b-q4-k-m',
      captionModel: 'zipformer-streaming-zh-en'
    })
    const bridge = createMockPrefBridge({ prefs: savedPrefs })
    setPreferenceBridge(bridge)

    const catalogItem = (
      patch: Partial<ModelViewItem> & { id: string }
    ): ModelViewItem =>
      ({
        version: 'v1',
        provider: 'sherpa-onnx',
        task: 'asr',
        verification: 'verified',
        capabilities: [],
        license: 'MIT',
        commercialUse: 'allowed',
        redistribution: 'restricted',
        archiveSizeBytes: 1000,
        state: 'INSTALLED',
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
        canLoad: true,
        canUnload: false,
        canDelete: false,
        leaseProtected: false,
        ...patch
      }) as ModelViewItem
    const catalog: ModelViewItem[] = [
      catalogItem({ id: 'sensevoice-int8', task: 'asr', state: 'READY' }),
      catalogItem({ id: 'another-asr-int8', task: 'asr' }),
      catalogItem({ id: 'zipformer-streaming-zh-en', task: 'asr', state: 'READY' }),
      catalogItem({ id: 'blocked-asr', task: 'asr', verification: 'blocked' }),
      catalogItem({ id: 'absent-asr', task: 'asr', state: 'ABSENT', installedOnDisk: false }),
      catalogItem({ id: 'silero-vad', task: 'vad', state: 'READY' }),
      catalogItem({ id: 'kokoro-int8-multi-lang-v1_1', task: 'tts', abilityGroup: 'tts' }),
      catalogItem({ id: 'blocked-tts', task: 'tts', abilityGroup: 'tts', verification: 'blocked' }),
      catalogItem({ id: 'qwen3-0.6b-q4-k-m', task: 'llm', abilityGroup: 'text', provider: 'llamacpp' }),
      catalogItem({ id: 'llama-text-int8', task: 'llm', abilityGroup: 'text', provider: 'llamacpp' })
    ]
    setModelsBridge({ listCatalog: vi.fn(async () => catalog) } as never)

    const pinia = createPinia()
    setActivePinia(pinia)
    const runtime = useRuntimeStore(pinia)
    const availableSnap = {
      ...createEmptySnapshot(),
      connState: 'connected' as const,
      ownership: 'managed' as const,
      capabilities: {
        ...createEmptySnapshot().capabilities,
        text: { task: 'text', status: 'available' as const, modelId: 'qwen3-0.6b-q4-k-m' }
      }
    }
    runtime.applySnapshot(availableSnap)

    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [pinia, router, createDesktopI18n('zh-CN')] }
    })
    try {
      await flushPromises()
      await activateSettingsTab(wrapper, 'audio')
      await flushPromises()

      const optionValues = (testid: string) =>
        Array.from(
          (wrapper.get(`[data-testid="${testid}"]`).element as HTMLSelectElement).options
        ).map((o) => o.value)
      const selectValue = (testid: string) =>
        (wrapper.get(`[data-testid="${testid}"]`).element as HTMLSelectElement).value

      // 普通识别：已安装且未禁用，不含流式/VAD/合成/文本与缺失项。
      expect(optionValues('select-asr-model')).toEqual(['', 'sensevoice-int8', 'another-asr-int8'])
      expect(selectValue('select-asr-model')).toBe('sensevoice-int8')
      // 流式字幕：仅 zipformer-streaming-zh-en。
      expect(optionValues('select-caption-model')).toEqual(['', 'zipformer-streaming-zh-en'])
      expect(selectValue('select-caption-model')).toBe('zipformer-streaming-zh-en')
      // 合成：排禁用；已选离线缺失值保留并标当前不可用。
      expect(optionValues('select-tts-model')).toEqual([
        '',
        'kokoro-int8-multi-lang-v1_1',
        'offline-tts-missing'
      ])
      expect(selectValue('select-tts-model')).toBe('offline-tts-missing')
      const ttsOptions = Array.from(
        (wrapper.get('[data-testid="select-tts-model"]').element as HTMLSelectElement).options
      )
      expect(ttsOptions[2].textContent).toContain('当前不可用')
      // 文本：服务支持（capability available）时可选已安装文本模型。
      expect(optionValues('select-llm-model')).toEqual(['', 'qwen3-0.6b-q4-k-m', 'llama-text-int8'])
      expect(selectValue('select-llm-model')).toBe('qwen3-0.6b-q4-k-m')
      expect(
        (wrapper.get('[data-testid="select-llm-model"]').element as HTMLSelectElement).disabled
      ).toBe(false)

      // 服务不支持文本时禁用且说明原因（已选值保留在禁用控件中，不静默丢失）。
      runtime.applySnapshot({
        ...availableSnap,
        capabilities: {
          ...availableSnap.capabilities,
          text: { task: 'text', status: 'missing' as const }
        }
      })
      await flushPromises()
      expect(
        (wrapper.get('[data-testid="select-llm-model"]').element as HTMLSelectElement).disabled
      ).toBe(true)
      expect(wrapper.get('[data-testid="settings-llm-model-note"]').text()).toContain('暂不支持')
      expect(selectValue('select-llm-model')).toBe('qwen3-0.6b-q4-k-m')

      runtime.applySnapshot(availableSnap)
      await flushPromises()
      await wrapper.get('[data-testid="select-asr-model"]').setValue('another-asr-int8')
      await wrapper.get('[data-testid="select-tts-model"]').setValue('kokoro-int8-multi-lang-v1_1')
      await wrapper.get('[data-testid="select-llm-model"]').setValue('llama-text-int8')
      await wrapper.get('[data-testid="select-caption-model"]').setValue('')
      await flushPromises()
      expect(bridge.savePreferences).not.toHaveBeenCalled()

      await wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
      await flushPromises()
      expect(bridge.savePreferences).toHaveBeenCalledWith(
        expect.objectContaining({
          audio: expect.objectContaining({
            asrModel: 'another-asr-int8',
            ttsModel: 'kokoro-int8-multi-lang-v1_1',
            llmModel: 'llama-text-int8',
            captionModel: ''
          })
        })
      )

      // 取消只回已保存基线，不回更早的旧选择。
      await wrapper.get('[data-testid="select-asr-model"]').setValue('sensevoice-int8')
      await wrapper.get('[data-testid="settings-cancel-btn"]').trigger('click')
      await flushPromises()
      expect(selectValue('select-asr-model')).toBe('another-asr-int8')
      expect(selectValue('select-caption-model')).toBe('')
    } finally {
      setModelsBridge(wailsModelsBridge)
      wrapper.unmount()
    }
  })

  it('D09 英文页签长名称换行结构：页签容器可换行、页签正文字号且不竖排', async () => {
    setPreferenceBridge(createMockPrefBridge())
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [createPinia(), router, createDesktopI18n('en')] }
    })
    await flushPromises()

    expect(wrapper.findAll('[role="tab"]').map((t) => t.text().trim())).toEqual([
      'General',
      'Audio',
      'Service & Performance',
      'Privacy & Permissions'
    ])
    const tablist = wrapper.get('[role="tablist"]')
    expect(tablist.classes()).toContain('flex-wrap')
    for (const t of wrapper.findAll('[role="tab"]')) {
      expect(t.classes()).toContain('v-text-body')
      expect(t.classes()).toContain('min-w-0')
      expect(t.classes()).not.toContain('text-xs')
      expect(t.classes()).not.toContain('text-sm')
      expect(t.classes()).not.toContain('[writing-mode:vertical-rl]')
    }
  })

  it('D03 智能处理保护策略选择、外部只读、重启提示与草稿取消重试', async () => {
    const prefs = createDefaultPreferences()
    prefs.audio.llmModel = 'qwen3-0.6b-q4-k-m'
    const bridge = createMockPrefBridge({ prefs })
    bridge.savePreferences = vi
      .fn()
      .mockRejectedValueOnce(new Error('服务正忙，请完成任务后重试'))
      .mockImplementationOnce(async (next: Preferences) => ({
        ...next,
        updatedAt: '2026-12-27T08:00:00Z'
      }))
    setPreferenceBridge(bridge)

    const pinia = createPinia()
    setActivePinia(pinia)
    const runtime = useRuntimeStore()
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

    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [pinia, router, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()
    await activateSettingsTab(wrapper, 'audio')
    await flushPromises()

    // 1. 默认保护策略为 strict，且说明兼容表达与其它否定/数字/保护词仍受检查
    const protectionSelect = wrapper.get('[data-testid="select-rewrite-protection"]')
    expect((protectionSelect.element as HTMLSelectElement).value).toBe('strict')
    expect(wrapper.get('[data-testid="settings-rewrite-protection-desc"]').text()).toContain('严格')
    expect(wrapper.get('[data-testid="settings-rewrite-protection-desc"]').text()).toContain('能不能→能否')
    expect(wrapper.get('[data-testid="settings-rewrite-protection-desc"]').text()).toContain('挺好的→不错')
    expect(wrapper.get('[data-testid="settings-rewrite-protection-desc"]').text()).toContain('数字')
    expect(wrapper.get('[data-testid="settings-rewrite-protection-desc"]').text()).toContain('保护词')
    expect(wrapper.get('[data-testid="settings-rewrite-protection-desc"]').text()).not.toMatch(/[;；]/)

    // 2. 单纯改默认文字处理模式不提示重启；选 smart 时显示模型提示（已加载）
    await wrapper.get('[data-testid="select-text-mode"]').setValue('smart')
    await flushPromises()
    expect(wrapper.find('[data-testid="settings-rewrite-restart-notice"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="rewrite-model-hint"]').text()).toContain('qwen3-0.6b-q4-k-m')
    expect(wrapper.get('[data-testid="rewrite-model-hint"]').text()).toContain('已加载')

    // 3. 切换保护策略为 balanced，且当前受管服务运行时提示重启（含忙时重试提示）
    await protectionSelect.setValue('balanced')
    await flushPromises()
    const restartNotice = wrapper.get('[data-testid="settings-rewrite-restart-notice"]')
    expect(restartNotice.text()).toContain('重启')
    expect(restartNotice.text()).toContain('重试')
    expect(restartNotice.text()).not.toMatch(/[;；]/)

    // 4. 取消恢复草稿到 strict 且重启提示消失
    await wrapper.get('[data-testid="settings-cancel-btn"]').trigger('click')
    await flushPromises()
    expect((protectionSelect.element as HTMLSelectElement).value).toBe('strict')
    expect(wrapper.find('[data-testid="settings-rewrite-restart-notice"]').exists()).toBe(false)

    // 5. 再次改回 balanced 并保存，首次失败保留草稿可重试，重试成功
    await protectionSelect.setValue('balanced')
    await flushPromises()
    await wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="settings-error"]').text()).toContain('重试')
    expect((protectionSelect.element as HTMLSelectElement).value).toBe('balanced')

    await wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.savePreferences).toHaveBeenLastCalledWith(
      expect.objectContaining({
        textProcessing: expect.objectContaining({
          rewriteProtection: 'balanced'
        })
      })
    )

    // 6. 外部服务只读：禁用保护策略且不提示重启本地服务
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
    expect((wrapper.get('[data-testid="select-rewrite-protection"]').element as HTMLSelectElement).disabled).toBe(true)
    expect(wrapper.get('[data-testid="settings-rewrite-protection-external"]').text()).toContain('只读')
    expect(wrapper.find('[data-testid="settings-rewrite-restart-notice"]').exists()).toBe(false)

    wrapper.unmount()
  })

  it('D03 关闭档：未知值回严格，切换取消恢复与保存 off', async () => {
    expect(normalizeRewriteProtection('off')).toBe('off')
    expect(normalizeRewriteProtection('balanced')).toBe('balanced')
    expect(normalizeRewriteProtection('unknown')).toBe('strict')
    expect(normalizeRewriteProtection()).toBe('strict')

    const prefs = createDefaultPreferences()
    prefs.textProcessing.rewriteProtection = 'unknown' as Preferences['textProcessing']['rewriteProtection']
    const { bridge, wrapper } = await mountSettingsForAudio('zh-CN', prefs)
    const select = wrapper.get('[data-testid="select-rewrite-protection"]')
    const value = () => (select.element as HTMLSelectElement).value
    const desc = () => wrapper.get('[data-testid="settings-rewrite-protection-desc"]').text()
    const restart = () => wrapper.find('[data-testid="settings-rewrite-restart-notice"]')
    const click = async (testId: string) => {
      await wrapper.get(`[data-testid="${testId}"]`).trigger('click')
      await flushPromises()
    }

    // 默认与未知值均显示严格，选项顺序为严格、平衡、关闭
    expect(select.findAll('option').map((o) => o.element.getAttribute('value'))).toEqual(['strict', 'balanced', 'off'])
    expect(value()).toBe('strict')

    // 选关闭：显示风险说明、不暗示关闭模型，仍提示重启
    await select.setValue('off')
    await flushPromises()
    expect(value()).toBe('off')
    expect(desc()).not.toMatch(/[:：;；]/)
    expect(desc()).toContain('智能纠错和润色仍会运行')
    expect(desc()).toContain('可能改动否定词、数字和术语')
    expect(desc()).toContain('快速纠错或原文')
    expect(desc()).toContain('保护词')
    expect(desc()).not.toMatch(/关闭模型|停用模型|不会运行/)
    expect(restart().exists()).toBe(true)
    expect(restart().text()).toContain('重试')

    // 取消恢复严格基线并隐藏重启提示
    await click('settings-cancel-btn')
    expect(value()).toBe('strict')
    expect(restart().exists()).toBe(false)

    // 保存 off 后切到平衡再取消，恢复为已保存 off
    await select.setValue('off')
    await flushPromises()
    await click('settings-save-btn')
    expect(bridge.savePreferences).toHaveBeenLastCalledWith(
      expect.objectContaining({
        textProcessing: expect.objectContaining({ rewriteProtection: 'off' })
      })
    )
    expect(value()).toBe('off')
    expect(restart().exists()).toBe(false)
    await select.setValue('balanced')
    await flushPromises()
    expect(restart().exists()).toBe(true)
    await click('settings-cancel-btn')
    expect(value()).toBe('off')
    expect(restart().exists()).toBe(false)
    wrapper.unmount()
  })

  it('D03 关闭档加载、重开保存、双语说明与外部只读', async () => {
    const prefs = createDefaultPreferences()
    prefs.textProcessing.rewriteProtection = 'off'
    const first = await mountSettingsForAudio('zh-CN', prefs)
    expect((first.wrapper.get('[data-testid="select-rewrite-protection"]').element as HTMLSelectElement).value).toBe('off')

    // 修改无关项保存仍保留 off
    await first.wrapper.get('[data-testid="toggle-auto-gain"]').setValue(true)
    await first.wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()
    expect(first.bridge.savePreferences).toHaveBeenLastCalledWith(
      expect.objectContaining({
        textProcessing: expect.objectContaining({ rewriteProtection: 'off' })
      })
    )
    first.wrapper.unmount()

    // 重开仍加载 off
    const reopened = await mountSettingsForAudio('zh-CN', prefs, { bridge: first.bridge })
    expect((reopened.wrapper.get('[data-testid="select-rewrite-protection"]').element as HTMLSelectElement).value).toBe('off')
    reopened.wrapper.unmount()

    // 英文界面：off 标签、简明风险说明与取消恢复
    const enPrefs = createDefaultPreferences()
    enPrefs.general.language = 'en'
    enPrefs.textProcessing.rewriteProtection = 'off'
    const en = await mountSettingsForAudio('en', enPrefs)
    const enSelect = en.wrapper.get('[data-testid="select-rewrite-protection"]')
    expect((enSelect.element as HTMLSelectElement).value).toBe('off')
    expect(enSelect.findAll('option').map((o) => o.text())).toEqual(['Strict (default)', 'Balanced', 'Off'])
    const enDesc = en.wrapper.get('[data-testid="settings-rewrite-protection-desc"]').text()
    expect(enDesc).not.toMatch(/[:：;；]/)
    expect(enDesc).toContain('still run')
    expect(enDesc).toContain('negations, numbers, or terms')
    expect(enDesc).toContain('original meaning')
    expect(enDesc).toContain('quick correction or the raw text')
    expect(enDesc).toContain('Protected terms')
    expect(enDesc.toLowerCase()).not.toMatch(/turns? off|disabled|no llm|stops? (smart|polish)/)

    await enSelect.setValue('balanced')
    await flushPromises()
    expect(en.wrapper.find('[data-testid="settings-rewrite-restart-notice"]').exists()).toBe(true)
    await en.wrapper.get('[data-testid="settings-cancel-btn"]').trigger('click')
    await flushPromises()
    expect((enSelect.element as HTMLSelectElement).value).toBe('off')
    expect(en.wrapper.find('[data-testid="settings-rewrite-restart-notice"]').exists()).toBe(false)

    // 外部服务只读（英文与中文）
    en.runtime.applySnapshot(minimalRuntimeSnapshot('external'))
    await flushPromises()
    expect((en.wrapper.get('[data-testid="select-rewrite-protection"]').element as HTMLSelectElement).disabled).toBe(true)
    expect(en.wrapper.get('[data-testid="settings-rewrite-protection-external"]').text()).toContain('Read-only')
    expect(en.wrapper.find('[data-testid="settings-rewrite-restart-notice"]').exists()).toBe(false)
    en.wrapper.unmount()

    const zhExternal = await mountSettingsForAudio('zh-CN', prefs, { ownership: 'external' })
    const zhExternalSelect = zhExternal.wrapper.get('[data-testid="select-rewrite-protection"]')
    expect((zhExternalSelect.element as HTMLSelectElement).disabled).toBe(true)
    expect((zhExternalSelect.element as HTMLSelectElement).value).toBe('off')
    expect(zhExternal.wrapper.get('[data-testid="settings-rewrite-protection-external"]').text()).toContain('只读')
    expect(zhExternal.wrapper.find('[data-testid="settings-rewrite-restart-notice"]').exists()).toBe(false)
    zhExternal.wrapper.unmount()
  })


  it('D03 旧偏好缺少或为空的保护策略保存时保持省略', async () => {
    const missing = createDefaultPreferences()
    const first = await mountSettingsForAudio('zh-CN', missing)
    await first.wrapper.get('[data-testid="toggle-auto-gain"]').setValue(true)
    await first.wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()
    const savedMissing = vi.mocked(first.bridge.savePreferences).mock.calls.at(-1)?.[0]
    expect(savedMissing?.audio.autoGain).toBe(true)
    expect(savedMissing?.textProcessing.defaultMode).toBe('fast')
    expect(savedMissing?.textProcessing).not.toHaveProperty('rewriteProtection')
    first.wrapper.unmount()

    const empty = createDefaultPreferences()
    empty.textProcessing.rewriteProtection = '' as Preferences['textProcessing']['rewriteProtection']
    const second = await mountSettingsForAudio('zh-CN', empty)
    expect((second.wrapper.get('[data-testid="select-rewrite-protection"]').element as HTMLSelectElement).value).toBe('strict')
    await second.wrapper.get('[data-testid="toggle-auto-gain"]').setValue(true)
    await second.wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
    await flushPromises()
    const savedEmpty = vi.mocked(second.bridge.savePreferences).mock.calls.at(-1)?.[0]
    expect(savedEmpty?.textProcessing).not.toHaveProperty('rewriteProtection')
    second.wrapper.unmount()
  })


  it('D03 设置草稿从缺失模型 A 切到已安装模型 B 时，不复用 A 的 missing/loading 状态误报 B', async () => {
    const prefs = createDefaultPreferences()
    prefs.audio.llmModel = 'missing-model-a'
    prefs.textProcessing.defaultMode = 'smart'
    setPreferenceBridge(createMockPrefBridge({ prefs }))
    setModelsBridge({
      ...wailsModelsBridge,
      listCatalog: vi.fn(async () => [
        {
          id: 'installed-model-b',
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
      ])
    })

    const pinia = createPinia()
    setActivePinia(pinia)
    const runtime = useRuntimeStore()
    runtime.applySnapshot({
      ...createEmptySnapshot(),
      connState: 'connected',
      ownership: 'managed',
      healthy: true,
      ready: true,
      capabilities: {
        ...createEmptySnapshot().capabilities,
        text: { task: 'text', status: 'available', modelId: 'missing-model-a' }
      }
    })
    useRewriteStore().capabilities = {
      ...useRewriteStore().capabilities,
      serviceConnected: true,
      llmAvailable: false,
      llmStatus: 'loading',
      llmModelId: 'missing-model-a'
    }

    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/settings')
    await router.isReady()
    const wrapper = mount(SettingsPage, {
      global: { plugins: [pinia, router, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()
    await activateSettingsTab(wrapper, 'audio')
    await flushPromises()

    expect(wrapper.get('[data-testid="rewrite-model-hint"]').text()).toContain('missing-model-a')
    await wrapper.get('[data-testid="select-llm-model"]').setValue('installed-model-b')
    await flushPromises()
    const hintText = wrapper.get('[data-testid="rewrite-model-hint"]').text()
    expect(hintText).toContain('installed-model-b')
    expect(hintText).toContain('首次使用时按需加载')
    expect(hintText).not.toContain('缺失')
    expect(hintText).not.toContain('正在加载')

    setModelsBridge(wailsModelsBridge)
    wrapper.unmount()
  })

  it('D09 音频设置区提供字幕标点三种策略、双语说明、缺模型回退提示与模型管理入口，且不误列 punctuation 到 ASR/TTS/LLM', async () => {
    setSpeechBridge(wailsSpeechBridge)
    setSynthesisBridge(wailsSynthesisBridge)
    setModelsBridge({
      ...wailsModelsBridge,
      listCatalog: vi.fn(async () => [
        {
          id: 'sensevoice-int8',
          version: '2024-07-17',
          provider: 'sherpa-onnx',
          task: 'asr',
          format: 'onnx',
          quantization: 'int8',
          verification: 'verified',
          capabilities: ['offline'],
          license: 'FunASR',
          commercialUse: 'unknown',
          redistribution: 'restricted',
          archiveSizeBytes: 100,
          state: 'READY',
          refCount: 0,
          recommended: true,
          requiredForOnboarding: true,
          requiresLicenseConfirm: false,
          commercialWarning: false,
          abilityGroup: 'asr_vad',
          approvedForBasic: true,
          defaultForAbility: true,
          installedOnDisk: true,
          diskSizeBytes: 100,
          downloadable: false,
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
          archiveSizeBytes: 100,
          state: 'INSTALLED',
          refCount: 0,
          recommended: false,
          requiredForOnboarding: false,
          requiresLicenseConfirm: false,
          commercialWarning: false,
          abilityGroup: 'tts',
          approvedForBasic: true,
          defaultForAbility: true,
          installedOnDisk: true,
          diskSizeBytes: 100,
          downloadable: false,
          canLoad: true,
          canUnload: false,
          canDelete: true,
          leaseProtected: false
        },
        {
          id: 'ct-transformer-zh-en-int8',
          version: '2024-04-12',
          provider: 'sherpa-onnx',
          task: 'punctuation',
          format: 'onnx',
          quantization: 'int8',
          verification: 'unverified',
          capabilities: ['punctuation', 'languages:zh,en'],
          license: 'unknown',
          commercialUse: 'unknown',
          redistribution: 'unknown',
          archiveSizeBytes: 64717756,
          state: 'INSTALLED',
          refCount: 0,
          recommended: false,
          requiredForOnboarding: false,
          requiresLicenseConfirm: true,
          commercialWarning: false,
          abilityGroup: 'text',
          approvedForBasic: false,
          defaultForAbility: false,
          installedOnDisk: true,
          diskSizeBytes: 79727975,
          downloadable: true,
          canLoad: true,
          canUnload: false,
          canDelete: true,
          leaseProtected: false
        }
      ])
    })

    for (const locale of ['zh-CN', 'en'] as const) {
      const prefBridge = createMockPrefBridge()
      setPreferenceBridge(prefBridge)
      const pinia = createPinia()
      setActivePinia(pinia)
      const router = createRouter({ history: createMemoryHistory(), routes })
      await router.push('/settings')
      await router.isReady()
      const wrapper = mount(SettingsPage, {
        global: { plugins: [pinia, router, createDesktopI18n(locale)] }
      })
      await flushPromises()
      await activateSettingsTab(wrapper, 'audio')
      await flushPromises()

      // 不误列 punctuation 到 ASR / TTS / LLM 选择器
      for (const testId of ['select-asr-model', 'select-tts-model', 'select-llm-model']) {
        const optionValues = wrapper
          .get(`[data-testid="${testId}"]`)
          .findAll('option')
          .map((o) => o.element.getAttribute('value'))
        expect(optionValues).not.toContain('ct-transformer-zh-en-int8')
      }

      // 与默认字幕模型同区，存在字幕标点选择器，缺省 auto，选项简短
      const punctSelect = wrapper.get('[data-testid="select-caption-punctuation"]')
      expect((punctSelect.element as HTMLSelectElement).value).toBe('auto')
      const options = punctSelect.findAll('option')
      expect(options.map((o) => o.element.getAttribute('value'))).toEqual(['raw', 'auto', 'accurate'])
      if (locale === 'zh-CN') {
        expect(options.map((o) => o.text())).toEqual(['保留原文', '自动补标点（推荐）', '高精度'])
      } else {
        expect(options.map((o) => o.text())).toEqual(['Original', 'Auto punctuation (Recommended)', 'Accurate'])
      }

      // 提示额外模型按需加载、缺模型回退原文以及模型管理入口；ct-transformer 已安装但未载入且 unverified 未限制时不应误报未安装或错误
      const note = wrapper.get('[data-testid="caption-punctuation-note"]')
      expect(note.text()).toContain('ct-transformer-zh-en-int8')
      expect(note.classes().join(' ')).not.toContain('danger')
      if (locale === 'zh-CN') {
        expect(note.text()).toContain('已安装')
        expect(note.text()).toContain('按需加载')
        expect(note.text()).not.toContain('未安装')
      } else {
        expect(note.text()).toContain('Installed')
        expect(note.text()).toContain('on demand')
        expect(note.text()).not.toContain('Not installed')
      }
      expect(wrapper.get('[data-testid="caption-punctuation-models-link"]').exists()).toBe(true)

      await punctSelect.setValue('accurate')
      await flushPromises()
      expect(wrapper.get('[data-testid="caption-punctuation-note"]').text()).toContain('sensevoice-int8')

      if (locale === 'zh-CN') {
        await wrapper.get('[data-testid="settings-save-btn"]').trigger('click')
        await flushPromises()
        expect(prefBridge.savePreferences).toHaveBeenCalled()
        const savedArg = vi.mocked(prefBridge.savePreferences).mock.calls.at(-1)?.[0]
        expect(savedArg?.audio.captionPunctuation).toBe('accurate')
      }
      wrapper.unmount()
    }

    // 状态区分：目录未知保守、未安装、受限（开启 restrictModelStartup 时 unverified 受限）
    const piniaState = createPinia()
    setActivePinia(piniaState)
    const prefBridgeState = createMockPrefBridge()
    setPreferenceBridge(prefBridgeState)
    setModelsBridge({
      ...wailsModelsBridge,
      listCatalog: vi.fn(async () => [])
    })
    const routerState = createRouter({ history: createMemoryHistory(), routes })
    await routerState.push('/settings')
    await routerState.isReady()
    const wrapperUnknown = mount(SettingsPage, {
      global: { plugins: [piniaState, routerState, createDesktopI18n('zh-CN')] }
    })
    await flushPromises()
    await activateSettingsTab(wrapperUnknown, 'audio')
    await flushPromises()
    const unknownNote = wrapperUnknown.get('[data-testid="caption-punctuation-note"]').text()
    expect(unknownNote).not.toContain('未安装')
    expect(unknownNote).toContain('ct-transformer-zh-en-int8')
    wrapperUnknown.unmount()

    setModelsBridge(wailsModelsBridge)
  })
})
