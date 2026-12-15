import { LOCAL_PARAKEET_ID } from '@/types/models'
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { getModelsBridge } from '@/services/models'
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
      embedding: []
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

  async function refreshCatalog(): Promise<void> {
    loadingCatalog.value = true
    try {
      // 默认展示全部支持的模型列表，高级模式仅控制详细技术字段展示
      const list = await getModelsBridge().listCatalog(true)
      models.value = list
      const kit = list.find(m => m.kitProgress)?.kitProgress
      if (kit) progressByModel.value['dictation-basic'] = kit
      for (const item of list) {
        if (item.activeOperation) progressByModel.value[item.id] = item.activeOperation
      }
      actionError.value = null
    } catch (err) {
      actionError.value = normalizeError(err)
    } finally {
      loadingCatalog.value = false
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
      if (request === detailRequest && detailOpen.value && detail.id === id) selectedDetail.value = detail
    } catch (err) {
      if (request === detailRequest) actionError.value = normalizeError(err)
    } finally {
      if (request === detailRequest) loadingDetail.value = false
    }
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
    const opID = progressByModel.value[id]?.operationId ?? models.value.find(m => m.id === id)?.activeOperation?.operationId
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
  }

  function disposeEvents(): void {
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
    installModel,
    cancelInstall,
    setLocalParakeetEnabled,
    loadModel,
    unloadModel,
    toggleAutoLoad,
    deleteModel,
    releaseIdleModels,
    handleProgressEvent,
    initEvents,
    disposeEvents
  }
})
