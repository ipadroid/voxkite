import { describe, it, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import { routes } from '@/router'
import DictationPage from '@/pages/DictationPage.vue'
import LearningContextPanel from '@/components/LearningContextPanel.vue'
import { setDictationBridge, type DictationBridge } from '@/services/dictation'
import { setPreferenceBridge, type PreferenceBridge } from '@/services/preferences'
import { setRewriteBridge, type RewriteBridge } from '@/services/rewrite'
import { setLearningBridge, type LearningBridge } from '@/services/learning'
import type { LearningState } from '@/types/learning'

function createTestI18n(locale: 'zh-CN' | 'en' = 'zh-CN') {
  return createI18n({
    legacy: false,
    locale,
    messages: { 'zh-CN': {}, en: {} }
  })
}

function createLearningState(overrides: Partial<LearningState> = {}): LearningState {
  return {
    config: {
      autoLearnEnabled: false,
      contextAwareEnabled: false,
      maxEntries: 200,
      maxCandidates: 100,
      retentionDays: 30,
      minOccurrences: 2,
      ...overrides.config
    },
    candidates: overrides.candidates ?? [],
    learned: overrides.learned ?? [],
    revokedCount: overrides.revokedCount ?? 0,
    updatedAt: overrides.updatedAt ?? ''
  }
}

function createLearningBridge(state: LearningState): LearningBridge {
  return {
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
    setLearningBridge(createLearningBridge(createLearningState()))
    const wrapper = mount(LearningContextPanel, { global: { plugins: [createTestI18n('en')] } })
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

  it('从 ?tab=dictionary 切到词汇学习后，点击建议词条空态入口仍可切回个人词典并展示引导', async () => {
    setLearningBridge(
      createLearningBridge(
        createLearningState({
          config: {
            autoLearnEnabled: false,
            contextAwareEnabled: false,
            maxEntries: 200,
            maxCandidates: 100,
            retentionDays: 30,
            minOccurrences: 3
          }
        })
      )
    )

    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/dictation?tab=dictionary')
    await router.isReady()

    const wrapper = mount(DictationPage, {
      global: { plugins: [createTestI18n('zh-CN'), router] }
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="dictionary-panel"]').exists()).toBe(true)

    await wrapper.find('[data-testid="tab-learning"]').trigger('click')
    await flushPromises()

    const howTo = wrapper.find('[data-testid="learning-how-to"]')
    expect(howTo.exists()).toBe(true)
    expect(howTo.text()).toContain('语音输入快捷键')
    expect(howTo.text()).toContain('15 秒')
    expect(howTo.text()).toContain('等长替换')
    expect(howTo.text()).toContain('保留上下文')
    expect(howTo.text()).toContain('1 秒')
    expect(howTo.text()).toContain('建议词条')
    expect(howTo.text()).toContain('3 次')
    expect(howTo.text()).toContain('自动加入个人词典')
    expect(howTo.text()).toContain('小鹿')
    expect(howTo.text()).toContain('晓露')
    expect(howTo.text()).toContain('试说一句')
    expect(howTo.text()).toContain('上下文辅助')

    const dictEntry = wrapper.find('[data-testid="open-dictionary-from-candidates"]')
    expect(dictEntry.exists()).toBe(true)
    expect(wrapper.find('[data-testid="open-dictionary-from-learned"]').exists()).toBe(false)

    await dictEntry.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="dictionary-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="learning-context-panel"]').exists()).toBe(false)
  })

  it('英文界面显示精简操作引导、动态阈值与单一建议词条空态入口', async () => {
    setLearningBridge(
      createLearningBridge(
        createLearningState({
          config: {
            autoLearnEnabled: false,
            contextAwareEnabled: false,
            maxEntries: 200,
            maxCandidates: 100,
            retentionDays: 30,
            minOccurrences: 4
          }
        })
      )
    )

    const wrapper = mount(LearningContextPanel, {
      global: { plugins: [createTestI18n('en')] }
    })
    await flushPromises()

    const howTo = wrapper.find('[data-testid="learning-how-to"]')
    expect(howTo.exists()).toBe(true)
    expect(howTo.text()).toContain('shortcut')
    expect(howTo.text()).toContain('15s')
    expect(howTo.text()).toContain('in place')
    expect(howTo.text()).toContain('1s')
    expect(howTo.text()).toContain('Candidate Corrections')
    expect(howTo.text()).toContain('4 dictations')
    expect(howTo.text()).toContain('openai')
    expect(howTo.text()).toContain('OpenAI')
    expect(howTo.text()).toContain('Try it here')
    expect(howTo.text()).toContain('Context assistance')

    const dictEntry = wrapper.find('[data-testid="open-dictionary-from-candidates"]')
    expect(dictEntry.exists()).toBe(true)
    expect(wrapper.find('[data-testid="open-dictionary-from-learned"]').exists()).toBe(false)
    await dictEntry.trigger('click')
    expect(wrapper.emitted('open-dictionary')).toHaveLength(1)
  })

  it('单字原词候选在中英文界面显示仅支持手动加入及影响其他词提示', async () => {
    setLearningBridge(
      createLearningBridge(
        createLearningState({
          config: {
            autoLearnEnabled: true,
            contextAwareEnabled: false,
            maxEntries: 200,
            maxCandidates: 100,
            retentionDays: 30,
            minOccurrences: 2
          },
          candidates: [
            {
              id: 'lc_single',
              original: '日',
              corrected: '世',
              sourceApp: 'Notes',
              occurrences: 2,
              firstSeenAt: '',
              lastSeenAt: '',
              expiresAt: ''
            },
            {
              id: 'lc_multi',
              original: '沃克斯凯特',
              corrected: 'Voxkite',
              sourceApp: 'Notes',
              occurrences: 1,
              firstSeenAt: '',
              lastSeenAt: '',
              expiresAt: ''
            }
          ]
        })
      )
    )

    const zhWrapper = mount(LearningContextPanel, {
      global: { plugins: [createTestI18n('zh-CN')] }
    })
    await flushPromises()
    const singleHintZh = zhWrapper.find('[data-testid="single-char-candidate-hint-lc_single"]')
    expect(singleHintZh.exists()).toBe(true)
    expect(singleHintZh.text()).toContain('手动')
    expect(singleHintZh.text()).toContain('完整词')
    expect(zhWrapper.find('[data-testid="single-char-candidate-hint-lc_multi"]').exists()).toBe(false)

    const enWrapper = mount(LearningContextPanel, {
      global: { plugins: [createTestI18n('en')] }
    })
    await flushPromises()
    const singleHintEn = enWrapper.find('[data-testid="single-char-candidate-hint-lc_single"]')
    expect(singleHintEn.exists()).toBe(true)
    expect(singleHintEn.text()).toContain('manual-only')
    expect(singleHintEn.text()).toContain('full word')
  })
})
