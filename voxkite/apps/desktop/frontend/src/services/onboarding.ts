import { Call, Events } from '@wailsio/runtime'
import type { PermissionKind, PermissionSummary } from '@/types/preferences'
import type {
  AudioDeviceInfo,
  CatalogModelItem,
  EnvironmentReport,
  InstallOperationRef,
  MicTestSession,
  OnboardingState,
  QuickASRResult,
  TaskRef
} from '@/types/onboarding'

const SERVICE_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.OnboardingService'

export interface OnboardingBridge {
  getState(): Promise<OnboardingState>
  shouldShowWizard(): Promise<boolean>
  setStep(step: number): Promise<OnboardingState>
  selectInputDevice(deviceID: string): Promise<OnboardingState>
  skip(): Promise<OnboardingState>
  complete(): Promise<OnboardingState>
  reset(): Promise<OnboardingState>
  detectEnvironment(): Promise<EnvironmentReport>
  getPermissions(): Promise<PermissionSummary>
  openSystemPermissionSettings(kind: PermissionKind): Promise<void>
  listRecommendedModels(): Promise<CatalogModelItem[]>
  installModel(modelID: string, acceptedLicense: boolean): Promise<InstallOperationRef>
  cancelInstall(opID: string): Promise<void>
  listInputDevices(): Promise<AudioDeviceInfo[]>
  startMicTest(deviceID: string): Promise<MicTestSession>
  stopMicTest(): Promise<void>
  startQuickASR(deviceID: string): Promise<TaskRef>
  stopQuickASR(sessionID: string): Promise<QuickASRResult>
  cancelQuickASR(sessionID: string): Promise<void>
  onEvent<T = unknown>(eventName: string, handler: (payload: T) => void): () => void
}

function isWailsRuntimeAvailable(): boolean {
  return typeof window !== 'undefined' && Boolean((window as Record<string, unknown>)._wails)
}

async function callGo<T>(method: string, ...args: unknown[]): Promise<T> {
  if (!isWailsRuntimeAvailable()) {
    throw new Error('Wails runtime is not available in current environment')
  }
  return Call.ByName(`${SERVICE_FQN}.${method}`, ...args)
}

export const wailsOnboardingBridge: OnboardingBridge = {
  getState: () => callGo<OnboardingState>('GetState'),
  shouldShowWizard: () => callGo<boolean>('ShouldShowWizard'),
  setStep: (step) => callGo<OnboardingState>('SetStep', step),
  selectInputDevice: (deviceID) => callGo<OnboardingState>('SelectInputDevice', deviceID),
  skip: () => callGo<OnboardingState>('Skip'),
  complete: () => callGo<OnboardingState>('Complete'),
  reset: () => callGo<OnboardingState>('Reset'),
  detectEnvironment: () => callGo<EnvironmentReport>('DetectEnvironment'),
  getPermissions: () => callGo<PermissionSummary>('GetPermissions'),
  openSystemPermissionSettings: (kind) => callGo<void>('OpenSystemPermissionSettings', kind),
  listRecommendedModels: () => callGo<CatalogModelItem[]>('ListRecommendedModels'),
  installModel: (modelID, acceptedLicense) =>
    callGo<InstallOperationRef>('InstallModel', modelID, acceptedLicense),
  cancelInstall: (opID) => callGo<void>('CancelInstall', opID),
  listInputDevices: () => callGo<AudioDeviceInfo[]>('ListInputDevices'),
  startMicTest: (deviceID) => callGo<MicTestSession>('StartMicTest', deviceID),
  stopMicTest: () => callGo<void>('StopMicTest'),
  startQuickASR: (deviceID) => callGo<TaskRef>('StartQuickASR', deviceID),
  stopQuickASR: (sessionID) => callGo<QuickASRResult>('StopQuickASR', sessionID),
  cancelQuickASR: (sessionID) => callGo<void>('CancelQuickASR', sessionID),
  onEvent<T>(eventName: string, handler: (payload: T) => void): () => void {
    if (!isWailsRuntimeAvailable()) {
      return () => {}
    }
    const off = Events.On(eventName, (ev: { data?: T }) => {
      handler((ev?.data ?? ev) as T)
    })
    return typeof off === 'function' ? off : () => {}
  }
}

let activeBridge: OnboardingBridge = wailsOnboardingBridge

export function setOnboardingBridge(bridge: OnboardingBridge): void {
  activeBridge = bridge
}

export function getOnboardingBridge(): OnboardingBridge {
  return activeBridge
}
