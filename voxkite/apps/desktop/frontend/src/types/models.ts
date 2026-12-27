import type { WakeStatus } from './dictation'
import type {
  CatalogModelItem,
  InstallOperationRef,
  ModelInstallStage,
  ModelProgressEvent,
  ModelResidencyInfo
} from './onboarding'
import type {
  AudioBudgetInfo,
  ConnState,
  Ownership,
  ReleaseIdleResult,
  ServiceError
} from './runtime'

export type {
  CatalogModelItem,
  InstallOperationRef,
  ModelInstallStage,
  ModelProgressEvent,
  ModelResidencyInfo,
  ReleaseIdleResult,
  ServiceError
}

export type AbilityGroup = 'asr_vad' | 'tts' | 'text' | 'embedding' | 'kws'
export type ModelAbilityFilter = 'all' | AbilityGroup

export interface ModelDirectoryInfo {
  currentDir: string
  configuredDir: string
  defaultDir: string
  exists: boolean
  ownership: Ownership
  notice?: string
}

export interface ModelFileEntry {
  relativePath: string
  size: number
  sha256: string
}

export interface ModelViewItem extends CatalogModelItem {
  wakePhase?: WakeStatus['phase']
  wakeReason?: WakeStatus['reason']
  wakeEnabled?: boolean
  integrity?: 'valid' | 'missing' | 'damaged'
  localStartupAllowed?: boolean
  localParakeetEnabled?: boolean
  abilityGroup: AbilityGroup
  approvedForBasic: boolean
  defaultForAbility: boolean
  nativeCompat?: string[]
  sourceCommit?: string
  verifiedAt?: string
  verifiedBy?: string
  activeOperation?: ModelProgressEvent
  installedOnDisk: boolean
  localPath?: string
  diskSizeBytes: number
  downloadable: boolean
  canLoad: boolean
  canUnload: boolean
  canDelete: boolean
  leaseProtected: boolean
  autoLoad?: boolean
}

export interface ModelDetail extends ModelViewItem {
  downloadUrl?: string
  downloadCompanions?: { relativePath: string; url: string }[]
  files?: ModelFileEntry[]
  totalFileBytes: number
}

export interface ModelActionResult {
  modelId: string
  action: 'load' | 'unload' | string
  operationId?: string
  state: string
}

export interface ModelDeleteResult {
  modelId: string
  version?: string
  removed: boolean
}

export interface ResourceOverview {
  connState: ConnState
  ownership: Ownership
  endpoint: string
  healthy: boolean
  ready: boolean
  cpuPercent: number | null
  memoryBytes: number | null
  activeTasks: number
  loadedModels: number
  idleLoadedModels: number
  inUseModels: number
  audioBudget: AudioBudgetInfo
  performanceMode: string
  idleModelIds: string[]
  inUseModelIds: string[]
  collectedAt: string
}

export const EVENT_MODEL_PROGRESS = 'model.progress'
export const EVENT_RUNTIME_STATUS = 'runtime.status'

export const LOCAL_PARAKEET_ID = 'parakeet-tdt-0.6b-v3-int8'
