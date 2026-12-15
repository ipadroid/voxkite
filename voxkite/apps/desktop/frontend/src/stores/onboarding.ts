import { computed, ref } from 'vue'
import { defineStore } from 'pinia'
import { getOnboardingBridge } from '@/services/onboarding'
import type { PermissionKind } from '@/types/preferences'
import type {
  AudioDeviceInfo,
  AudioLevelEvent,
  CatalogModelItem,
  EnvironmentReport,
  MicTestSession,
  ModelProgressEvent,
  OnboardingState,
  QuickASRResult
} from '@/types/onboarding'

function extractErrorMessage(err: unknown, fallback: string): string {
  if (err && typeof err === 'object' && 'message' in err && typeof (err as { message: unknown }).message === 'string') {
    return (err as { message: string }).message
  }
  if (typeof err === 'string' && err.trim() !== '') {
    return err
  }
  return fallback
}

export const useOnboardingStore = defineStore('onboarding', () => {
  const wizardOpen = ref(false)
  const state = ref<OnboardingState>({
    status: 'pending',
    currentStep: 0,
    acceptedLicenses: {},
    updatedAt: ''
  })

  const environment = ref<EnvironmentReport | null>(null)
  const loadingEnv = ref(false)
  const envError = ref('')
  const actionError = ref('')

  const devices = ref<AudioDeviceInfo[]>([])
  const selectedDeviceId = ref('default')
  const loadingDevices = ref(false)
  const micTestSession = ref<MicTestSession | null>(null)
  const micBars = ref<number[]>([0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0])
  const micRms = ref(0)
  const micError = ref('')

  const acceptedLicenses = ref<Record<string, boolean>>({})
  const modelProgressMap = ref<Record<string, ModelProgressEvent>>({})
  const modelErrorMap = ref<Record<string, string>>({})

  const quickASRState = ref<'idle' | 'recording' | 'processing' | 'completed' | 'failed'>('idle')
  const quickASRSessionId = ref('')
  const quickASRResult = ref<QuickASRResult | null>(null)
  const quickASRError = ref('')

  const currentStep = computed(() => state.value.currentStep)
  const recommendedModels = computed<CatalogModelItem[]>(
    () => environment.value?.recommendedModels ?? []
  )

  async function init(): Promise<void> {
    const bridge = getOnboardingBridge()
    try {
      const loaded = await bridge.getState()
      state.value = loaded
      if (loaded.selectedInputDevice) {
        selectedDeviceId.value = loaded.selectedInputDevice
      }
      // A previous version's ID-only license flag is not consent to different artifacts.
      acceptedLicenses.value = {}
      const shouldShow = await bridge.shouldShowWizard()
      wizardOpen.value = shouldShow
      if (shouldShow) {
        await detectEnvironment()
      }
    } catch (err) {
      actionError.value = extractErrorMessage(err, '初始化首次使用向导失败')
    }
  }

  async function openWizard(): Promise<void> {
    wizardOpen.value = true
    actionError.value = ''
    await detectEnvironment()
  }

  async function reopenWizard(): Promise<void> {
    const bridge = getOnboardingBridge()
    actionError.value = ''
    try {
      const resetState = await bridge.reset()
      state.value = resetState
      wizardOpen.value = true
      await detectEnvironment()
    } catch (err) {
      actionError.value = extractErrorMessage(err, '重新打开向导失败')
    }
  }

  function closeWizard(): void {
    void cleanupActiveAudio()
    wizardOpen.value = false
  }

  async function detectEnvironment(): Promise<void> {
    const bridge = getOnboardingBridge()
    loadingEnv.value = true
    envError.value = ''
    try {
      const report = await bridge.detectEnvironment()
      environment.value = report
      const kit = report.recommendedModels.find(m => m.kitProgress)?.kitProgress
      if (kit) modelProgressMap.value['dictation-basic'] = kit
    } catch (err) {
      envError.value = extractErrorMessage(err, '环境检测失败')
    } finally {
      loadingEnv.value = false
    }
  }

  async function goToStep(step: number): Promise<void> {
    if (step < 0 || step > 3) return
    await cleanupActiveAudio()
    actionError.value = ''
    const bridge = getOnboardingBridge()
    try {
      const updated = await bridge.setStep(step)
      state.value = updated
    } catch {
      state.value = { ...state.value, currentStep: step }
    }
    if (step === 1 && devices.value.length === 0) {
      await loadInputDevices()
    }
  }

  async function nextStep(): Promise<void> {
    if (state.value.currentStep < 3) {
      await goToStep(state.value.currentStep + 1)
    } else {
      await completeWizard()
    }
  }

  async function prevStep(): Promise<void> {
    if (state.value.currentStep > 0) {
      await goToStep(state.value.currentStep - 1)
    }
  }

  async function skipWizard(): Promise<void> {
    await cleanupActiveAudio()
    const bridge = getOnboardingBridge()
    try {
      state.value = await bridge.skip()
      wizardOpen.value = false
    } catch (err) {
      actionError.value = extractErrorMessage(err, '保存跳过状态失败')
      wizardOpen.value = false
    }
  }

  async function completeWizard(): Promise<void> {
    await cleanupActiveAudio()
    const bridge = getOnboardingBridge()
    try {
      state.value = await bridge.complete()
      wizardOpen.value = false
    } catch (err) {
      actionError.value = extractErrorMessage(err, '保存完成状态失败')
    }
  }

  async function refreshPermissions(): Promise<void> {
    const bridge = getOnboardingBridge()
    try {
      const perms = await bridge.getPermissions()
      if (environment.value) {
        environment.value = { ...environment.value, permissions: perms }
      }
    } catch (err) {
      actionError.value = extractErrorMessage(err, '刷新系统权限失败')
    }
  }

  async function openPermissionSettings(kind: PermissionKind): Promise<void> {
    const bridge = getOnboardingBridge()
    try {
      await bridge.openSystemPermissionSettings(kind)
    } catch (err) {
      actionError.value = extractErrorMessage(err, '打开系统设置失败')
    }
  }

  async function loadInputDevices(): Promise<void> {
    const bridge = getOnboardingBridge()
    loadingDevices.value = true
    micError.value = ''
    try {
      const list = await bridge.listInputDevices()
      devices.value = list
      if (list.length > 0 && !list.some((d) => d.id === selectedDeviceId.value)) {
        const def = list.find((d) => d.isDefault) ?? list[0]
        selectedDeviceId.value = def.id
      }
    } catch (err) {
      micError.value = extractErrorMessage(err, '枚举输入设备失败')
    } finally {
      loadingDevices.value = false
    }
  }

  async function selectInputDevice(deviceID: string): Promise<void> {
    selectedDeviceId.value = deviceID
    const bridge = getOnboardingBridge()
    try {
      state.value = await bridge.selectInputDevice(deviceID)
    } catch {
      // 非致命持久化失败不阻断当前选择
    }
  }

  async function startMicTest(): Promise<void> {
    const bridge = getOnboardingBridge()
    micError.value = ''
    try {
      const sess = await bridge.startMicTest(selectedDeviceId.value)
      micTestSession.value = sess
    } catch (err) {
      micError.value = extractErrorMessage(err, '启动麦克风试音失败')
    }
  }

  async function stopMicTest(): Promise<void> {
    const bridge = getOnboardingBridge()
    try {
      await bridge.stopMicTest()
    } catch {
      // 忽略停止时的兜底错误
    } finally {
      micTestSession.value = null
      micBars.value = [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0]
      micRms.value = 0
    }
  }

  function handleAudioLevel(ev: AudioLevelEvent): void {
    if (!micTestSession.value?.active) return
    micRms.value = ev.rms
    if (Array.isArray(ev.bars) && ev.bars.length > 0) {
      micBars.value = ev.bars.slice(0, 12)
    }
  }

  function toggleLicenseAccepted(modelID: string, accepted: boolean): void {
    acceptedLicenses.value = { ...acceptedLicenses.value, [modelID]: accepted }
    if (accepted && modelErrorMap.value[modelID]) {
      const next = { ...modelErrorMap.value }
      delete next[modelID]
      modelErrorMap.value = next
    }
  }

  async function installModel(modelID: string): Promise<void> {
    const accepted = Boolean(acceptedLicenses.value[modelID])
    if (!accepted) {
      modelErrorMap.value = {
        ...modelErrorMap.value,
        [modelID]: 'LICENSE_NOT_ACCEPTED'
      }
      return
    }
    const nextErr = { ...modelErrorMap.value }
    delete nextErr[modelID]
    modelErrorMap.value = nextErr

    const bridge = getOnboardingBridge()
    try {
      const ref = await bridge.installModel(modelID, true)
      if (modelProgressMap.value[modelID]?.operationId === ref.operationId) return
      modelProgressMap.value = {
        ...modelProgressMap.value,
        [modelID]: {
          operationId: ref.operationId,
          modelId: modelID,
          stage: ref.stage,
          bytesDone: 0,
          bytesTotal: -1,
          updatedAt: new Date().toISOString()
        }
      }
    } catch (err) {
      modelErrorMap.value = {
        ...modelErrorMap.value,
        [modelID]: extractErrorMessage(err, '发起模型下载失败')
      }
    }
  }

  async function cancelInstall(modelID: string): Promise<void> {
    const op = modelProgressMap.value[modelID]
    if (!op) return
    const bridge = getOnboardingBridge()
    try {
      await bridge.cancelInstall(op.operationId)
      // Only the daemon's terminal event can acknowledge cancellation.
    } catch (err) {
      modelErrorMap.value = {
        ...modelErrorMap.value,
        [modelID]: extractErrorMessage(err, '取消下载失败')
      }
    }
  }

  async function retryInstall(modelID: string): Promise<void> {
    await installModel(modelID)
  }

  function handleModelProgress(ev: ModelProgressEvent): void {
    modelProgressMap.value = {
      ...modelProgressMap.value,
      [ev.modelId]: ev
    }
    if (ev.stage === 'failed' && ev.error) {
      modelErrorMap.value = {
        ...modelErrorMap.value,
        [ev.modelId]: ev.error.message || ev.error.code
      }
    }
    if (ev.modelId === 'dictation-basic') {
      if (['failed','completed','cancelled'].includes(ev.stage)) void detectEnvironment()
      return
    }
    if (ev.stage === 'completed' && environment.value) {
      const updatedModels = environment.value.recommendedModels.map((m) =>
        m.id === ev.modelId ? { ...m, state: 'installed' } : m
      )
      const installed = Array.from(
        new Set([...environment.value.verifiedInstalledModels, ev.modelId])
      )
      environment.value = {
        ...environment.value,
        recommendedModels: updatedModels,
        verifiedInstalledModels: installed
      }
    }
  }

  async function startQuickASR(): Promise<void> {
    const bridge = getOnboardingBridge()
    quickASRError.value = ''
    quickASRResult.value = null
    try {
      const ref = await bridge.startQuickASR(selectedDeviceId.value)
      quickASRSessionId.value = ref.sessionId || ref.taskId
      quickASRState.value = 'recording'
    } catch (err) {
      quickASRState.value = 'failed'
      quickASRError.value = extractErrorMessage(err, '启动首次体验识别失败')
    }
  }

  async function stopQuickASR(): Promise<void> {
    if (!quickASRSessionId.value) return
    const bridge = getOnboardingBridge()
    quickASRState.value = 'processing'
    try {
      const res = await bridge.stopQuickASR(quickASRSessionId.value)
      quickASRResult.value = res
      quickASRState.value = 'completed'
    } catch (err) {
      quickASRState.value = 'failed'
      quickASRError.value = extractErrorMessage(err, '识别失败')
    } finally {
      quickASRSessionId.value = ''
    }
  }

  async function cancelQuickASR(): Promise<void> {
    const sid = quickASRSessionId.value
    quickASRSessionId.value = ''
    quickASRState.value = 'idle'
    if (!sid) return
    const bridge = getOnboardingBridge()
    try {
      await bridge.cancelQuickASR(sid)
    } catch {
      // 取消时忽略错误
    }
  }

  async function cleanupActiveAudio(): Promise<void> {
    if (micTestSession.value?.active) {
      await stopMicTest()
    }
    if (quickASRSessionId.value) {
      await cancelQuickASR()
    }
  }

  return {
    wizardOpen,
    state,
    currentStep,
    environment,
    recommendedModels,
    loadingEnv,
    envError,
    actionError,
    devices,
    selectedDeviceId,
    loadingDevices,
    micTestSession,
    micBars,
    micRms,
    micError,
    acceptedLicenses,
    modelProgressMap,
    modelErrorMap,
    quickASRState,
    quickASRResult,
    quickASRError,
    init,
    openWizard,
    reopenWizard,
    closeWizard,
    detectEnvironment,
    goToStep,
    nextStep,
    prevStep,
    skipWizard,
    completeWizard,
    refreshPermissions,
    openPermissionSettings,
    loadInputDevices,
    selectInputDevice,
    startMicTest,
    stopMicTest,
    handleAudioLevel,
    toggleLicenseAccepted,
    installModel,
    cancelInstall,
    retryInstall,
    handleModelProgress,
    startQuickASR,
    stopQuickASR,
    cancelQuickASR
  }
})
