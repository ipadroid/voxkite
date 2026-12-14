import { defineStore } from 'pinia'
import { ref } from 'vue'
import { getLearningBridge } from '@/services/learning'
import type { ContextPacket, LearningConfig, LearningState } from '@/types/learning'

const DEFAULT_CONFIG: LearningConfig = {
  autoLearnEnabled: false,
  contextAwareEnabled: false,
  maxEntries: 200,
  maxCandidates: 100,
  retentionDays: 30,
  minOccurrences: 2
}

export const useLearningStore = defineStore('learning', () => {
  const state = ref<LearningState>({
    config: { ...DEFAULT_CONFIG },
    candidates: [],
    learned: [],
    revokedCount: 0,
    updatedAt: ''
  })
  const loading = ref(false)
  const saving = ref(false)
  const error = ref('')
  const previewPacket = ref<ContextPacket | null>(null)
  let unsub: (() => void) | null = null

  function subscribeEvents(): void {
    if (unsub) return
    unsub = getLearningBridge().onLearningUpdated((next) => {
      state.value = next
    })
  }

  function unsubscribeEvents(): void {
    if (unsub) {
      unsub()
      unsub = null
    }
  }

  async function loadState(): Promise<void> {
    loading.value = true
    error.value = ''
    try {
      state.value = await getLearningBridge().getState()
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    } finally {
      loading.value = false
    }
  }

  async function setAutoLearnEnabled(enabled: boolean): Promise<void> {
    saving.value = true
    error.value = ''
    try {
      state.value = await getLearningBridge().setAutoLearnEnabled(enabled)
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    } finally {
      saving.value = false
    }
  }

  async function setContextAwareEnabled(enabled: boolean): Promise<void> {
    saving.value = true
    error.value = ''
    try {
      state.value = await getLearningBridge().setContextAwareEnabled(enabled)
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    } finally {
      saving.value = false
    }
  }

  async function adoptCandidate(candidateId: string): Promise<void> {
    saving.value = true
    error.value = ''
    try {
      await getLearningBridge().adoptCandidate(candidateId)
      await loadState()
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    } finally {
      saving.value = false
    }
  }

  async function dismissCandidate(candidateId: string): Promise<void> {
    saving.value = true
    error.value = ''
    try {
      await getLearningBridge().dismissCandidate(candidateId)
      await loadState()
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    } finally {
      saving.value = false
    }
  }

  async function toggleLearnedTerm(id: string, enabled: boolean): Promise<void> {
    saving.value = true
    error.value = ''
    try {
      await getLearningBridge().toggleLearnedTerm(id, enabled)
      await loadState()
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    } finally {
      saving.value = false
    }
  }

  async function revokeLearnedTerm(id: string): Promise<void> {
    saving.value = true
    error.value = ''
    try {
      await getLearningBridge().revokeLearnedTerm(id)
      await loadState()
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    } finally {
      saving.value = false
    }
  }

  async function clearAll(): Promise<void> {
    saving.value = true
    error.value = ''
    try {
      await getLearningBridge().clearAll()
      await loadState()
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    } finally {
      saving.value = false
    }
  }

  async function previewContext(sampleText: string): Promise<void> {
    error.value = ''
    try {
      previewPacket.value = await getLearningBridge().previewControlledContext({ sampleText })
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    }
  }

  return {
    state,
    loading,
    saving,
    error,
    previewPacket,
    subscribeEvents,
    unsubscribeEvents,
    loadState,
    setAutoLearnEnabled,
    setContextAwareEnabled,
    adoptCandidate,
    dismissCandidate,
    toggleLearnedTerm,
    revokeLearnedTerm,
    clearAll,
    previewContext
  }
})
