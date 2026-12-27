import { LOCAL_PARAKEET_ID } from '@/types/models'
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { getModelsBridge } from '@/services/models'
import type { WakeStatus } from '@/types/dictation'
import {
  EVENT_MODEL_PROGRESS,
  EVENT_RUNTIME_STATUS,
  type AbilityGroup,
  type ModelAbilityFilter,
  type ModelDetail,
  type ModelDirectoryInfo,
  type ModelProgressEvent,
  type ModelViewItem,
  type ReleaseIdleResult,
  type ResourceOverview,
  type ServiceError
} from '@/types/models'

const EVENT_DICTATION_WAKE = 'dictation.wake'

function isKwsModel(item: { abilityGroup?: string; task?: string }): boolean {
  return item.abilityGroup === 'kws' || item.task === 'kws'
}

function normalizeError(err: unknown): ServiceError {
  if (err && typeof err === 'object' && 'code' in err && 'message' in err) {
    return err as ServiceError
  }
  const message = err instanceof Error ? err.message : String(err)
  return {
    code: 'INTERNAL',
    message,
    retryable: false
  }
}

export const useModelsStore = defineStore('models', () => {
  const advancedMode = ref(false)
  const abilityFilter = ref<ModelAbilityFilter>('all')
  const models = ref<ModelViewItem[]>([])
  const overview = ref<ResourceOverview | null>(null)
  const directoryInfo = ref<ModelDirectoryInfo | null>(null)
  const directoryBusy = ref(false)
  const directoryError = ref<ServiceError | null>(null)
  const selectedDetail = ref<ModelDetail | null>(null)
  const detailOpen = ref(false)

  const loadingCatalog = ref(false)
  const loadingDetail = ref(false)
  const actionBusy = ref<Record<string, boolean>>({})
  const releasingIdle = ref(false)
  const actionError = ref<ServiceError | null>(null)
  const lastReleaseResult = ref<ReleaseIdleResult | null>(null)

  const acceptedLicenses = ref<Record<string, boolean>>({})
  const progressByModel = ref<Record<string, ModelProgressEvent>>({})

  let unsubs: Array<() => void> = []

  const groupedModels = computed<Record<AbilityGroup, ModelViewItem[]>>(() => {
    const groups: Record<AbilityGroup, ModelViewItem[]> = {
      asr_vad: [],
      tts: [],
      text: [],
      embedding: [],
      kws: []
    }
    for (const item of models.value) {
      const group = item.abilityGroup || 'text'
      if (!groups[group]) {
        groups[group] = []
      }
      groups[group].push(item)
    }
    return groups
  })

  const filteredModels = computed<ModelViewItem[]>(() => {
    if (abilityFilter.value === 'all') {
      return models.value
    }
    return models.value.filter((item) => item.abilityGroup === abilityFilter.value)
  })

  const autoLoadModels = computed<string[]>(() =>
    models.value.filter((item) => Boolean(item.autoLoad)).map((item) => item.id)
  )

  function setAbilityFilter(filter: ModelAbilityFilter): void {
    abilityFilter.value = filter
  }

  function isModelBusy(id: string): boolean {
    return Boolean(actionBusy.value[id])
  }

  function setModelBusy(id: string, busy: boolean): void {
    actionBusy.value = { ...actionBusy.value, [id]: busy }
  }

  function setLicenseAccepted(id: string, accepted: boolean): void {
    acceptedLicenses.value = { ...acceptedLicenses.value, [id]: accepted }
  }

  function effectiveProgress(item: ModelViewItem): ModelProgressEvent | undefined {
    return progressByModel.value[item.id] ?? item.activeOperation
  }

  function reconcileWakeProgress(item: ModelViewItem): void {
    const progress = progressByModel.value[item.id]
    if (!progress) return
    if (item.activeOperation
      ? item.activeOperation.operationId !== progress.operationId
      : item.wakePhase !== 'installing') {
      delete progressByModel.value[item.id]
    }
  }

  // Replace the whole entry: properties omitted by Go (such as a finished
  // activeOperation) must disappear from the previous snapshot as well.
  function syncWakeDetail(detail: ModelDetail): void {
    reconcileWakeProgress(detail)
    const idx = models.value.findIndex((item) => item.id === detail.id)
    if (idx >= 0) models.value[idx] = detail
  }

  let catalogRequest = 0
  let wakeRequest = 0
  async function refreshCatalog(): Promise<void> {
    const request = ++catalogRequest
    const started = wakeRequest
    loadingCatalog.value = true
    try {
      // 默认展示全部支持的模型列表，高级模式仅控制详细技术字段展示
      const list = (await getModelsBridge().listCatalog(true)).slice()
      if (request !== catalogRequest) return
      const idx = list.findIndex(isKwsModel)
      if (idx >= 0) {
        const newer = started !== wakeRequest && models.value.find(isKwsModel)
        if (newer) list[idx] = newer
        reconcileWakeProgress(list[idx])
      }
      models.value = list
      actionError.value = null
    } catch (err) {
      if (request === catalogRequest) actionError.value = normalizeError(err)
    } finally {
      if (request === catalogRequest) loadingCatalog.value = false
    }
  }

  async function refreshOverview(): Promise<void> {
    try {
      overview.value = await getModelsBridge().getResourceOverview()
    } catch {
      // 概览获取失败时不覆盖目录主错误，保留已有状态。
    }
  }

  async function refreshDirectory(): Promise<void> {
    try {
      directoryInfo.value = await getModelsBridge().getModelDirectory()
      directoryError.value = null
    } catch {
      // 旧版 mock 或测试环境未注入目录接口时保持静默兼容。
    }
  }

  async function setModelDirectory(dir: string): Promise<boolean> {
    directoryBusy.value = true
    directoryError.value = null
    try {
      directoryInfo.value = await getModelsBridge().setModelDirectory(dir)
      await refreshAll()
      return true
    } catch (err) {
      directoryError.value = normalizeError(err)
      return false
    } finally {
      directoryBusy.value = false
    }
  }

  async function pickAndSetModelDirectory(): Promise<boolean> {
    directoryBusy.value = true
    directoryError.value = null
    try {
      const picked = await getModelsBridge().pickModelDirectory()
      if (!picked) {
        return false
      }
      directoryInfo.value = await getModelsBridge().setModelDirectory(picked)
      await refreshAll()
      return true
    } catch (err) {
      directoryError.value = normalizeError(err)
      return false
    } finally {
      directoryBusy.value = false
    }
  }

  async function refreshAll(): Promise<void> {
    await Promise.all([refreshCatalog(), refreshOverview(), refreshDirectory()])
    if (detailOpen.value && selectedDetail.value) {
      await refreshSelectedDetail(selectedDetail.value.id)
    }
  }

  async function toggleAdvanced(next?: boolean): Promise<void> {
    advancedMode.value = typeof next === 'boolean' ? next : !advancedMode.value
  }

  let detailRequest = 0
  async function refreshSelectedDetail(id: string): Promise<void> {
    const request = ++detailRequest
    loadingDetail.value = true
    try {
      const detail = await getModelsBridge().getModelDetail(id)
      if (request === detailRequest && detailOpen.value && detail.id === id) {
        selectedDetail.value = detail
        if (isKwsModel(detail)) {
          wakeRequest++
          syncWakeDetail(detail)
        }
      }
    } catch (err) {
      if (request === detailRequest) actionError.value = normalizeError(err)
    } finally {
      if (request === detailRequest) loadingDetail.value = false
    }
  }

  async function verifyDetail(id: string): Promise<void> {
    actionError.value = null
    await refreshSelectedDetail(id)
  }

  async function openDetail(id: string): Promise<void> {
    selectedDetail.value = null
    detailOpen.value = true
    actionError.value = null
    await refreshSelectedDetail(id)
  }

  function closeDetail(): void {
    detailRequest++
    loadingDetail.value = false
    detailOpen.value = false
  }

  async function installModel(id: string): Promise<boolean> {
    const accepted = Boolean(acceptedLicenses.value[id])
    setModelBusy(id, true)
    actionError.value = null
    try {
      const ref = await getModelsBridge().installModel(id, accepted)
      // A fast local download can emit a newer progress event before the bridge resolves.
      if (progressByModel.value[id]?.operationId === ref.operationId) return true
      progressByModel.value = {
        ...progressByModel.value,
        [id]: {
          operationId: ref.operationId,
          modelId: id,
          stage: ref.stage,
          bytesDone: 0,
          bytesTotal: -1,
          updatedAt: new Date().toISOString()
        }
      }
      return true
    } catch (err) {
      actionError.value = normalizeError(err)
      return false
    } finally {
      setModelBusy(id, false)
    }
  }

  async function cancelInstall(id: string): Promise<void> {
    const opID =
      progressByModel.value[id]?.operationId ||
      models.value.find((m) => m.id === id)?.activeOperation?.operationId ||
      (selectedDetail.value?.id === id ? selectedDetail.value.activeOperation?.operationId : undefined)
    if (!opID) return
    setModelBusy(id, true)
    actionError.value = null
    try {
      await getModelsBridge().cancelInstall(opID)
    } catch (err) {
      actionError.value = normalizeError(err)
    } finally {
      setModelBusy(id, false)
    }
  }

  async function setLocalParakeetEnabled(enabled: boolean): Promise<void> {
    const id = LOCAL_PARAKEET_ID
    if (selectedDetail.value?.id !== id || isModelBusy(id) || overview.value?.ownership !== 'managed') return
    setModelBusy(id, true)
    actionError.value = null
    try {
      const bridge = getModelsBridge()
      if (!bridge.setLocalParakeetEnabled) throw new Error('Parakeet: UNSUPPORTED')
      await bridge.setLocalParakeetEnabled(enabled)
      delete progressByModel.value[id]
      await refreshAll()
    } catch (err) {
      actionError.value = normalizeError(err)
    } finally {
      setModelBusy(id, false)
    }
  }

  async function loadModel(id: string): Promise<boolean> {
    setModelBusy(id, true)
    actionError.value = null
    try {
      await getModelsBridge().loadModel(id)
      await refreshAll()
      return true
    } catch (err) {
      actionError.value = normalizeError(err)
      return false
    } finally {
      setModelBusy(id, false)
    }
  }

  async function unloadModel(id: string): Promise<boolean> {
    setModelBusy(id, true)
    actionError.value = null
    try {
      await getModelsBridge().unloadModel(id)
      await refreshAll()
      return true
    } catch (err) {
      actionError.value = normalizeError(err)
      return false
    } finally {
      setModelBusy(id, false)
    }
  }

  async function toggleAutoLoad(id: string): Promise<boolean> {
    const target = models.value.find((m) => m.id === id)
    const nextEnabled = !(target?.autoLoad)
    setModelBusy(id, true)
    actionError.value = null
    try {
      const updated = await getModelsBridge().setAutoLoadModel(id, nextEnabled)
      const enabledSet = new Set(updated)
      models.value = models.value.map((m) => ({
        ...m,
        autoLoad: enabledSet.has(m.id)
      }))
      return true
    } catch (err) {
      actionError.value = normalizeError(err)
      return false
    } finally {
      setModelBusy(id, false)
    }
  }

  async function deleteModel(id: string): Promise<boolean> {
    setModelBusy(id, true)
    actionError.value = null
    try {
      await getModelsBridge().deleteModel(id)
      await refreshAll()
      return true
    } catch (err) {
      actionError.value = normalizeError(err)
      return false
    } finally {
      setModelBusy(id, false)
    }
  }

  async function releaseIdleModels(): Promise<ReleaseIdleResult | null> {
    releasingIdle.value = true
    actionError.value = null
    try {
      const res = await getModelsBridge().releaseIdleModels()
      lastReleaseResult.value = res
      await refreshAll()
      return res
    } catch (err) {
      actionError.value = normalizeError(err)
      return null
    } finally {
      releasingIdle.value = false
    }
  }

  function handleProgressEvent(ev: ModelProgressEvent): void {
    if (!ev || !ev.modelId) return
    progressByModel.value = {
      ...progressByModel.value,
      [ev.modelId]: ev
    }
    if (ev.stage === 'completed' || ev.stage === 'failed' || ev.stage === 'cancelled') {
      void refreshAll()
    }
  }

  async function handleWakeEvent(ev: WakeStatus): Promise<void> {
    if (!ev?.phase) return
    const item = models.value.find(isKwsModel)
    if (!item) return
    if (detailOpen.value && selectedDetail.value?.id === item.id) {
      await refreshSelectedDetail(item.id)
      return
    }
    // Wake/pause can repeat on every utterance. Only the local KWS entry
    // changes, so do not enumerate daemon models and poll every status.
    const seq = ++wakeRequest
    try {
      const detail = await getModelsBridge().getModelDetail(item.id)
      if (seq === wakeRequest && detail.id === item.id) syncWakeDetail(detail)
    } catch (err) {
      if (seq === wakeRequest) actionError.value = normalizeError(err)
    }
  }

  function initEvents(): void {
    disposeEvents()
    const bridge = getModelsBridge()
    unsubs.push(
      bridge.onEvent<ModelProgressEvent>(EVENT_MODEL_PROGRESS, (ev) => {
        handleProgressEvent(ev)
      })
    )
    unsubs.push(
      bridge.onEvent(EVENT_RUNTIME_STATUS, () => {
        void refreshOverview()
      })
    )
    unsubs.push(
      bridge.onEvent<WakeStatus>(EVENT_DICTATION_WAKE, (ev) => {
        void handleWakeEvent(ev)
      })
    )
  }

  function disposeEvents(): void {
    wakeRequest++
    for (const off of unsubs) {
      try {
        off()
      } catch {
        // ignore cleanup error
      }
    }
    unsubs = []
  }

  return {
    advancedMode,
    abilityFilter,
    models,
    filteredModels,
    groupedModels,
    autoLoadModels,
    overview,
    directoryInfo,
    directoryBusy,
    directoryError,
    selectedDetail,
    detailOpen,
    loadingCatalog,
    loadingDetail,
    actionBusy,
    releasingIdle,
    actionError,
    lastReleaseResult,
    acceptedLicenses,
    progressByModel,
    setAbilityFilter,
    isModelBusy,
    setLicenseAccepted,
    effectiveProgress,
    refreshCatalog,
    refreshOverview,
    refreshDirectory,
    setModelDirectory,
    pickAndSetModelDirectory,
    refreshAll,
    toggleAdvanced,
    openDetail,
    closeDetail,
    verifyDetail,
    installModel,
    cancelInstall,
    setLocalParakeetEnabled,
    loadModel,
    unloadModel,
    toggleAutoLoad,
    deleteModel,
    releaseIdleModels,
    handleProgressEvent,
    handleWakeEvent,
    initEvents,
    disposeEvents
  }
})
