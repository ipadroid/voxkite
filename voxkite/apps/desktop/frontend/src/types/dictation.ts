import type { PermissionSummary, VoiceCommandLanguage } from './preferences'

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

export type VoiceCommands = 'off' | VoiceCommandLanguage

export interface DictationConfigView {
  voiceCommands?: VoiceCommands
  voiceCommandLanguage?: VoiceCommandLanguage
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

export interface WakeStatus {
  enabled: boolean
  installed: boolean
  phase: 'off' | 'starting' | 'listening' | 'paused' | 'error' | 'installing'
  reason: '' | 'model' | 'permission' | 'locked' | 'external' | 'busy' | 'playback' | 'device' | 'detector' | 'download' | 'commands' | 'storage' | 'unsupported'
  zhPhrase: string
  enPhrase: string
}

export interface VoicePhrases {
  zh: { wake: string; finish: string; cancel: string }
  en: { wake: string; finish: string; cancel: string }
}

export interface VoicePhraseConfig {
  current: VoicePhrases
  defaults: VoicePhrases
  field?: string
  error?: 'invalid' | 'duplicate' | 'model' | 'pronunciation' | 'storage'
}
