export interface TaskRef {
  taskId: string
  sessionId?: string
  model?: string
}

export type ConnState =
  | 'disconnected'
  | 'connecting'
  | 'connected'
  | 'reconnecting'
  | 'error'

export type Ownership = 'none' | 'managed' | 'external'

export type CapabilityStatus =
  | 'available'
  | 'missing'
  | 'loading'
  | 'incompatible'
  | 'busy'
  | 'error'
  | 'unknown'

export interface ServiceError {
  code: string
  message: string
  retryable: boolean
  detail?: string
}

export interface CapabilityItem {
  task: string
  status: CapabilityStatus
  modelId?: string
  reason?: string
}

export interface CapabilitySet {
  asr: CapabilityItem
  tts: CapabilityItem
  text: CapabilityItem
  embedding: CapabilityItem
  vad: CapabilityItem
}

export interface ModelResidencyInfo {
  id: string
  version: string
  provider: string
  task: string
  verification: string
  capabilities: string[]
  state: string
  refCount: number
  loadedAt?: string
  lastUsed?: string
  errorCode?: string
  retryable?: boolean
}

export interface AudioBudgetInfo {
  totalBytes: number
  usedBytes: number
  freeBytes: number
  byCategory?: Record<string, number>
  uncappedBytes: number
  globalBytes: number
  activeLeases: number
  rejected: number
}

export interface ResourceSnapshot {
  cpuPercent: number | null
  memoryBytes: number | null
  activeTasks: number
  loadedModels: number
  audioBudget: AudioBudgetInfo
  performanceMode: string
  collectedAt: string
}

export interface RuntimeSnapshot {
  epoch: number
  connState: ConnState
  ownership: Ownership
  endpoint: string
  externalAccess: boolean
  preferredPort?: number
  actualPort?: number
  portFallbackNotice?: string
  pid?: number
  version?: string
  healthy: boolean
  ready: boolean
  keepModelsResident?: boolean
  managedIdleTimeout?: string
  resources: ResourceSnapshot
  capabilities: CapabilitySet
  models?: ModelResidencyInfo[]
  lastError?: ServiceError
  updatedAt: string
}

export interface ReleaseIdleResult {
  released: string[]
  skipped?: Record<string, string>
  errors?: Record<string, string>
}

export const EVENT_RUNTIME_STATUS = 'runtime.status'
export const EVENT_DESKTOP_NAVIGATE = 'desktop.navigate'
export const EVENT_DESKTOP_OPEN_SERVICE_DIALOG = 'desktop.open-service-dialog'
