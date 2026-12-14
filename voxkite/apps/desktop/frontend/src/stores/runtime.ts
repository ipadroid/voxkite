import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { getRuntimeBridge } from '@/services/runtime'
import type { ReleaseIdleResult, RuntimeSnapshot, ServiceError } from '@/types/runtime'

export function createEmptySnapshot(): RuntimeSnapshot {
  return {
    epoch: 0,
    connState: 'disconnected',
    ownership: 'none',
    endpoint: '',
    externalAccess: false,
    healthy: false,
    ready: false,
    keepModelsResident: false,
    resources: {
      cpuPercent: null,
      memoryBytes: null,
      activeTasks: 0,
      loadedModels: 0,
      audioBudget: {
        totalBytes: 0,
        usedBytes: 0,
        freeBytes: 0,
        uncappedBytes: 0,
        globalBytes: 0,
        activeLeases: 0,
        rejected: 0
      },
      performanceMode: 'balanced',
      collectedAt: ''
    },
    capabilities: {
      asr: { task: 'asr', status: 'unknown' },
      tts: { task: 'tts', status: 'unknown' },
      text: { task: 'text', status: 'unknown' },
      embedding: { task: 'embedding', status: 'unknown' },
      vad: { task: 'vad', status: 'unknown' }
    },
    updatedAt: ''
  }
}

export const useRuntimeStore = defineStore('runtime', () => {
  const snapshot = ref<RuntimeSnapshot>(createEmptySnapshot())
  const busy = ref(false)
  const actionError = ref<ServiceError | null>(null)
  const lastReleaseResult = ref<ReleaseIdleResult | null>(null)
  const serviceDialogOpen = ref(false)

  const isConnected = computed(() => snapshot.value.connState === 'connected')
  const isExternal = computed(() => snapshot.value.ownership === 'external')
  const isManaged = computed(() => snapshot.value.ownership === 'managed')

  function applySnapshot(next: RuntimeSnapshot) {
    snapshot.value = next
  }

  async function refreshSnapshot() {
    try {
      const next = await getRuntimeBridge().snapshot()
      applySnapshot(next)
      actionError.value = null
    } catch (err) {
      actionError.value = normalizeError(err)
    }
  }

  async function handleStatusEvent(incoming: RuntimeSnapshot) {
    const prevEpoch = snapshot.value.epoch
    applySnapshot(incoming)
    // 若服务端 epoch 发生跳变（如断线重连或重启恢复），主动拉取一次权威快照
    if (prevEpoch > 0 && incoming.epoch !== prevEpoch) {
      await refreshSnapshot()
    }
  }

  async function startManaged(externalAccess = false) {
    busy.value = true
    actionError.value = null
    try {
      const next = await getRuntimeBridge().startManaged(externalAccess)
      applySnapshot(next)
    } catch (err) {
      actionError.value = normalizeError(err)
    } finally {
      busy.value = false
    }
  }

  async function stopManaged(force = false) {
    busy.value = true
    actionError.value = null
    try {
      const next = force
        ? await getRuntimeBridge().forceStopManaged()
        : await getRuntimeBridge().stopManaged()
      applySnapshot(next)
    } catch (err) {
      actionError.value = normalizeError(err)
    } finally {
      busy.value = false
    }
  }

  async function restartManaged() {
    busy.value = true
    actionError.value = null
    try {
      const next = await getRuntimeBridge().restartManaged()
      applySnapshot(next)
    } catch (err) {
      actionError.value = normalizeError(err)
    } finally {
      busy.value = false
    }
  }

  async function releaseIdleModels() {
    busy.value = true
    actionError.value = null
    try {
      lastReleaseResult.value = await getRuntimeBridge().releaseIdleModels()
      await refreshSnapshot()
    } catch (err) {
      actionError.value = normalizeError(err)
    } finally {
      busy.value = false
    }
  }

  async function setKeepModelsResident(keep: boolean): Promise<boolean> {
    busy.value = true
    actionError.value = null
    try {
      const next = await getRuntimeBridge().setKeepModelsResident(keep)
      applySnapshot(next)
      return true
    } catch (err) {
      actionError.value = normalizeError(err)
      return false
    } finally {
      busy.value = false
    }
  }

  function openServiceDialog() {
    actionError.value = null
    serviceDialogOpen.value = true
  }

  function closeServiceDialog() {
    serviceDialogOpen.value = false
  }

  return {
    snapshot,
    busy,
    actionError,
    lastReleaseResult,
    serviceDialogOpen,
    isConnected,
    isExternal,
    isManaged,
    applySnapshot,
    refreshSnapshot,
    handleStatusEvent,
    startManaged,
    stopManaged,
    restartManaged,
    releaseIdleModels,
    setKeepModelsResident,
    openServiceDialog,
    closeServiceDialog
  }
})

function normalizeError(err: unknown): ServiceError {
  if (err && typeof err === 'object' && 'code' in err && 'message' in err) {
    const se = err as ServiceError
    return {
      code: String(se.code),
      message: String(se.message),
      retryable: Boolean(se.retryable),
      detail: se.detail ? String(se.detail) : undefined
    }
  }
  return {
    code: 'INTERNAL',
    message: err instanceof Error ? err.message : String(err),
    retryable: false
  }
}
