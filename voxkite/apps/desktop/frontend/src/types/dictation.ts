import type { PermissionSummary } from './preferences'

export type DictationState =
  | 'idle'
  | 'preparing'
  | 'recording'
  | 'finalizing'
  | 'rewriting'
  | 'delivering'
  | 'completed'
  | 'failed'
  | 'cancelled'

export type TriggerMode = 'ptt' | 'toggle' | 'manual'

export interface HotkeyConfig {
  pttHotkey: string
  toggleHotkey: string
  pttEnabled: boolean
  toggleEnabled: boolean
}

export interface HotkeyConflict {
  field: string
  code: string
  message: string
  severity: 'error' | 'warning'
}

export interface TargetInfo {
  pid: number
  bundleId: string
  appName: string
  windowTitle?: string
  elementRole?: string
  elementSubrole?: string
  isEditable: boolean
  isSecureField: boolean
  verified: boolean
  reason?: string
}

export interface DeliveryResult {
  status: 'delivered' | 'blocked' | 'failed' | 'unknown' | ''
  method?: string
  reason?: string
  clipboardRestored: boolean
  retainedForCopy: boolean
}

export interface DictationError {
  code: string
  message: string
  retryable: boolean
}

export interface DictationSessionSnapshot {
  sessionId: string
  generation: number
  state: DictationState
  triggerMode?: TriggerMode
  textMode: string
  actualMode?: string
  target: TargetInfo
  partialText?: string
  rawText?: string
  selectedText?: string
  deliveryResult: DeliveryResult
  level: number
  durationMs: number
  fallbackReason?: string
  error?: DictationError
  cancelHint?: string
  updatedAt: string
}

export interface HotkeyUpdateRequest {
  pttHotkey: string
  toggleHotkey: string
  pttEnabled: boolean
  toggleEnabled: boolean
  showHud: boolean
  textMode?: string
}

export interface HotkeyUpdateResult {
  config: HotkeyConfig
  conflicts: HotkeyConflict[]
  saved: boolean
  active: boolean
  warning?: string
}

export interface DictationConfigView {
  hudStyle?: string
  hotkey: HotkeyConfig
  textMode: string
  showHud: boolean
  conflicts: HotkeyConflict[]
  permissions: PermissionSummary
  state: DictationSessionSnapshot
}

export interface TaskRef {
  taskId: string
  sessionId?: string
}

export interface AppProfile {
  id: string
  bundleId: string
  appName: string
  textMode: 'raw' | 'fast' | 'smart' | 'rewrite'
  language?: string
  vocabTag?: string
  enabled: boolean
  updatedAt?: string
}

export interface ResolvedProfile {
  matched: boolean
  profileId?: string
  appName?: string
  bundleId?: string
  textMode: 'raw' | 'fast' | 'smart' | 'rewrite'
  language?: string
  vocabTag?: string
  usesLlm: boolean
  fallbackReason?: string
}

export const EVENT_DICTATION_STATE = 'dictation.state'
