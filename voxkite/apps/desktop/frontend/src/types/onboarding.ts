import type { PermissionSummary } from './preferences'
import type { ConnState, ServiceError, TaskRef } from './runtime'

export type OnboardingStatus = 'pending' | 'completed' | 'skipped'

export interface OnboardingState {
  status: OnboardingStatus
  currentStep: number
  selectedInputDevice?: string
  acceptedLicenses?: Record<string, boolean>
  completedAt?: string
  skippedAt?: string
  updatedAt: string
}

export type ModelInstallStage =
  | 'queued'
  | 'downloading'
  | 'verifying'
  | 'completed'
  | 'failed'
  | 'cancelled'

export interface CatalogModelItem {
  id: string
  version: string
  provider: string
  task: string
  format?: string
  quantization?: string
  verification: string
  capabilities: string[]
  license: string
  licenseUrl?: string
  commercialUse: string
  redistribution: string
  sourceUrl?: string
  archiveSizeBytes: number
  installBytes?: number
  supportsKit?: boolean
  canDownload?: boolean
  kitProgress?: ModelProgressEvent
  sha256?: string
  state: string
  refCount: number
  loadedAt?: string
  lastUsed?: string
  errorCode?: string
  retryable?: boolean
  recommended: boolean
  requiredForOnboarding: boolean
  requiresLicenseConfirm: boolean
  commercialWarning: boolean
  blockedReason?: string
}

export interface ModelProgressEvent {
  operationId: string
  modelId: string
  stage: ModelInstallStage
  bytesDone: number
  cancelable?: boolean
  bytesTotal: number
  error?: ServiceError
  updatedAt: string
}

export interface InstallOperationRef {
  operationId: string
  modelId: string
  stage: ModelInstallStage
}

export interface EnvironmentReport {
  os: string
  arch: string
  cpuCores: number
  availableDiskBytes: number | null
  totalDiskBytes: number | null
  recommendedProfile: string
  daemonConnState: ConnState
  daemonConnected: boolean
  daemonHealthy: boolean
  daemonReady: boolean
  verifiedInstalledModels: string[]
  recommendedModels: CatalogModelItem[]
  catalogError?: ServiceError
  permissions: PermissionSummary
  checkedAt: string
}

export interface AudioDeviceInfo {
  id: string
  name: string
  isDefault: boolean
  channels?: number
}

export interface MicTestSession {
  sessionId: string
  deviceId: string
  active: boolean
}

export interface AudioLevelEvent {
  sessionId: string
  rms: number
  peak: number
  bars: number[]
}

export interface QuickASRResult {
  sessionId: string
  text: string
  durationMs: number
  modelId?: string
}

export type { TaskRef }

export const EVENT_MODEL_PROGRESS = 'model.progress'
export const EVENT_AUDIO_LEVEL = 'audio.level'
