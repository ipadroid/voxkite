import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import DictationPage from '@/pages/DictationPage.vue'
import LearningContextPanel from '@/components/LearningContextPanel.vue'
import { setDictationBridge, type DictationBridge } from '@/services/dictation'
import { setPreferenceBridge, type PreferenceBridge } from '@/services/preferences'
import { setRewriteBridge, type RewriteBridge } from '@/services/rewrite'
import { setLearningBridge, type LearningBridge } from '@/services/learning'
import type { LearningState } from '@/types/learning'

function createTestI18n() {
  return createI18n({
    legacy: false,
    locale: 'zh-CN',
    messages: { 'zh-CN': {}, en: {} }
  })
}

function setupDictationDeps() {
  const dictationBridge: DictationBridge = {
    getConfigView: vi.fn().mockResolvedValue({
      hotkey: { pttHotkey: 'RightOption', toggleHotkey: 'Option+Space', pttEnabled: true, toggleEnabled: true },
      textMode: 'fast',
      showHud: true,
      conflicts: [],
      permissions: { microphone: 'granted', accessibility: 'granted', inputMonitoring: 'granted' },
      state: { sessionId: '', generation: 0, state: 'idle', textMode: 'fast', target: {}, deliveryResult: {}, level: 0, durationMs: 0, updatedAt: '' }
    }),
    updateHotkeys: vi.fn(),
    setTextMode: vi.fn(),
    startManual: vi.fn(),
    stopManual: vi.fn(),
    cancelSession: vi.fn(),
    copyRetainedResult: vi.fn(),
    getLastResult: vi.fn().mockResolvedValue(''),
    onDictationState: vi.fn().mockReturnValue(() => {})
  }
  const prefBridge: PreferenceBridge = {
    getPreferences: vi.fn(),
    savePreferences: vi.fn(),
    listTerms: vi.fn().mockResolvedValue([]),
    upsertTerm: vi.fn(),
    deleteTerm: vi.fn(),
    toggleTerm: vi.fn(),
    getHistoryConfig: vi.fn().mockResolvedValue({ enabled: false, retentionDays: 30, maxEntries: 500 }),
    setHistoryEnabled: vi.fn(),
    setHistoryRetention: vi.fn(),
    searchHistory: vi.fn().mockResolvedValue([]),
    deleteHistoryItem: vi.fn(),
    clearHistory: vi.fn(),
    getPermissionSummary: vi.fn().mockResolvedValue({ microphone: 'granted', accessibility: 'granted', inputMonitoring: 'granted' }),
    openPermissionSettings: vi.fn()
  }
  const rewriteBridge: RewriteBridge = {
    getCapabilities: vi.fn().mockResolvedValue({
      defaultMode: 'fast',
      modes: ['raw', 'fast', 'smart', 'rewrite'],
      styles: [],
      serviceConnected: false,
      llmAvailable: false,
      llmStatus: 'unavailable'
    }),
    processText: vi.fn(),
    cancelTask: vi.fn()
  }
  setDictationBridge(dictationBridge)
  setPreferenceBridge(prefBridge)
  setRewriteBridge(rewriteBridge)
}

describe('D14 自动词汇学习与受控上下文感知', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    setupDictationDeps()
  })

  it('默认关闭状态展示、开关切换、候选采纳/忽略与一键撤销完整交互', async () => {
    let currentState: LearningState = {
      config: {
        autoLearnEnabled: false,
        contextAwareEnabled: false,
        maxEntries: 200,
        maxCandidates: 100,
        retentionDays: 30,
        minOccurrences: 2
      },
      candidates: [
        {
          id: 'lc_1',
          original: '沃克斯凯特',
          corrected: 'Voxkite',
          sourceApp: 'Notes',
          occurrences: 1,
          firstSeenAt: '',
          lastSeenAt: '',
          expiresAt: ''
        }
      ],
      learned: [
        {
          id: 'lt_1',
          vocabTermId: 'voc_1',
          original: 'kubernets',
          corrected: 'Kubernetes',
          sourceApp: 'Terminal',
          occurrences: 2,
          enabled: true,
          autoPromoted: true,
          adoptedAt: '',
          expiresAt: ''
        }
      ],
      revokedCount: 0,
      updatedAt: ''
    }

    const learningBridge: LearningBridge = {
      getState: vi.fn().mockImplementation(async () => currentState),
      updateConfig: vi.fn(),
      setAutoLearnEnabled: vi.fn().mockImplementation(async (enabled: boolean) => {
        currentState = { ...currentState, config: { ...currentState.config, autoLearnEnabled: enabled } }
        return currentState
      }),
      setContextAwareEnabled: vi.fn().mockImplementation(async (enabled: boolean) => {
        currentState = { ...currentState, config: { ...currentState.config, contextAwareEnabled: enabled } }
        return currentState
      }),
      adoptCandidate: vi.fn().mockImplementation(async (id: string) => {
        const c = currentState.candidates.find((x) => x.id === id)!
        const adopted = {
          id: 'lt_2',
          original: c.original,
          corrected: c.corrected,
          sourceApp: c.sourceApp,
          occurrences: c.occurrences,
          enabled: true,
          autoPromoted: false,
          adoptedAt: '',
          expiresAt: ''
        }
        currentState = {
          ...currentState,
          candidates: currentState.candidates.filter((x) => x.id !== id),
          learned: [adopted, ...currentState.learned]
        }
        return adopted
      }),
      dismissCandidate: vi.fn().mockResolvedValue(undefined),
      toggleLearnedTerm: vi.fn().mockImplementation(async (id: string, enabled: boolean) => {
        currentState = {
          ...currentState,
          learned: currentState.learned.map((x) => (x.id === id ? { ...x, enabled } : x))
        }
        return currentState.learned.find((x) => x.id === id)!
      }),
      revokeLearnedTerm: vi.fn().mockImplementation(async (id: string) => {
        currentState = {
          ...currentState,
          learned: currentState.learned.filter((x) => x.id !== id),
          revokedCount: currentState.revokedCount + 1
        }
      }),
      clearAll: vi.fn().mockImplementation(async () => {
        currentState = { ...currentState, candidates: [], learned: [], revokedCount: 0 }
      }),
      previewControlledContext: vi.fn().mockResolvedValue({
        allowed: false,
        sourceApp: 'Safari',
        truncated: false,
        blockedReason: 'secure_field_blocked'
      }),
      onLearningUpdated: vi.fn().mockReturnValue(() => {})
    }
    setLearningBridge(learningBridge)

    const wrapper = mount(DictationPage, {
      global: { plugins: [createTestI18n()] }
    })

    await wrapper.find('[data-testid="tab-learning"]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-testid="learning-context-panel"]').exists()).toBe(true)
    const boundaryNote = wrapper.find('[data-testid="auto-learn-boundary-note"]')
    expect(boundaryNote.exists()).toBe(true)
    expect(boundaryNote.text()).toContain('默认关闭')
    expect(boundaryNote.text()).toContain('15 秒')
    expect(boundaryNote.text()).toContain('仅读取刚插入')
    expect(boundaryNote.text()).toContain('不支持')
    expect(boundaryNote.text()).toContain('撤销')
    expect(boundaryNote.text()).toContain('长度不变')
    expect(wrapper.find('[data-testid="candidate-row-lc_1"]').text()).toContain('沃克斯凯特')
    expect(wrapper.find('[data-testid="learned-row-lt_1"]').text()).toContain('Kubernetes')

    expect(wrapper.get('h3').text()).toBe('从你的修改中学习')
    // 1. 开启自动词汇学习
    await wrapper.find('[data-testid="toggle-auto-learn"]').trigger('click')
    await flushPromises()
    expect(learningBridge.setAutoLearnEnabled).toHaveBeenCalledWith(true)

    // 2. 采纳候选词条
    await wrapper.find('[data-testid="adopt-candidate-lc_1"]').trigger('click')
    await flushPromises()
    expect(learningBridge.adoptCandidate).toHaveBeenCalledWith('lc_1')
    expect(wrapper.find('[data-testid="learning-candidates-empty"]').exists()).toBe(true)

    // 3. 一键撤销已学习词条
    await wrapper.find('[data-testid="revoke-learned-lt_1"]').trigger('click')
    await flushPromises()
    expect(learningBridge.revokeLearnedTerm).toHaveBeenCalledWith('lt_1')

    // 4. 开启上下文感知并检测密码框拦截预览
    await wrapper.find('[data-testid="toggle-context-aware"]').trigger('click')
    await flushPromises()
    expect(learningBridge.setContextAwareEnabled).toHaveBeenCalledWith(true)

    await wrapper.find('[data-testid="preview-context-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="context-preview-result"]').text()).toContain('secure_field_blocked')
  })

  it('英文界面说明默认关闭、15 秒范围限制、跳过与撤销', async () => {
    const state: LearningState = {
      config: {
        autoLearnEnabled: false,
        contextAwareEnabled: false,
        maxEntries: 200,
        maxCandidates: 100,
        retentionDays: 30,
        minOccurrences: 2
      },
      candidates: [],
      learned: [],
      revokedCount: 0,
      updatedAt: ''
    }
    const bridge: LearningBridge = {
      getState: vi.fn().mockResolvedValue(state),
      updateConfig: vi.fn(),
      setAutoLearnEnabled: vi.fn(),
      setContextAwareEnabled: vi.fn(),
      adoptCandidate: vi.fn(),
      dismissCandidate: vi.fn(),
      toggleLearnedTerm: vi.fn(),
      revokeLearnedTerm: vi.fn(),
      clearAll: vi.fn(),
      previewControlledContext: vi.fn(),
      onLearningUpdated: vi.fn().mockReturnValue(() => {})
    }
    setLearningBridge(bridge)
    const enI18n = createI18n({
      legacy: false,
      locale: 'en',
      messages: { 'zh-CN': {}, en: {} }
    })
    const wrapper = mount(LearningContextPanel, { global: { plugins: [enI18n] } })
    await flushPromises()
    const note = wrapper.find('[data-testid="auto-learn-boundary-note"]')
    expect(note.exists()).toBe(true)
    expect(note.text()).toContain('off by default')
    expect(note.text()).toContain('15 seconds')
    expect(note.text()).toContain('just-inserted')
    expect(note.text()).toContain('skipped')
    expect(note.text()).toContain('Revoke')
    expect(note.text()).toContain('length-preserving')
  })
})
