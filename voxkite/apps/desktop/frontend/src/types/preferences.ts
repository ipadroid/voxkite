export type LanguageCode = 'zh-CN' | 'en'
export type ThemeMode = 'light' | 'system'
export type PerformanceProfile = 'eco' | 'balanced'
export type TextProcessingMode = 'raw' | 'fast' | 'smart' | 'rewrite'
export type RewriteProtectionPolicy = 'strict' | 'balanced' | 'off'
export type CaptionPunctuationPolicy = 'raw' | 'auto' | 'accurate'

export interface GeneralPreferences {
  language: LanguageCode
  theme: ThemeMode
  fontSize: number
  servicePort?: number
  hideToTrayOnClose: boolean
  keepDaemonOnExit: boolean
  modelCacheDir?: string
  autoLoadModels?: string[]
  keepModelsResident?: boolean
}

export interface AudioPreferences {
  asrModel?: string
  ttsModel?: string
  llmModel?: string
  captionModel?: string
  captionPunctuation?: CaptionPunctuationPolicy
  dictationModel?: string

  inputDeviceId: string
  outputDeviceId: string
  autoGain: boolean
}

export interface PerformancePreferences {
  restrictModelStartup?: boolean
  profile: PerformanceProfile
  idleUnloadEnabled: boolean
  idleUnloadSeconds: number
}

export interface TextProcessingPreferences {
  defaultMode: TextProcessingMode
  rewriteProtection?: RewriteProtectionPolicy
}

export type VoiceCommandLanguage = 'zh' | 'en' | 'zh-en'

export interface DictationPreferences {
  wakeEnabled?: boolean
  voiceCommandLanguage?: VoiceCommandLanguage
  voiceCommands?: 'off' | VoiceCommandLanguage
  pttHotkey: string
  toggleHotkey: string
  pttEnabled: boolean
  toggleEnabled: boolean
  showHud: boolean
}

export interface PrivacyPreferences {
  saveAudio: boolean
  telemetryEnabled: boolean
  cloudSyncEnabled: boolean
}

export interface Preferences {
  version: number
  general: GeneralPreferences
  audio: AudioPreferences
  performance: PerformancePreferences
  textProcessing: TextProcessingPreferences
  dictation: DictationPreferences
  privacy: PrivacyPreferences
  updatedAt: string
}

export interface VocabularyTerm {
  id: string
  source: string
  target: string
  scope: string
  caseSensitive: boolean
  enabled: boolean
  note?: string
  createdAt?: string
  updatedAt?: string
}

export interface HistoryConfig {
  enabled: boolean
  retentionDays: number
  maxEntries: number
  updatedAt?: string
}

export interface HistoryItem {
  id: string
  text: string
  mode: string
  source: string
  status: string
  targetApp?: string
  createdAt: string
}

export interface AppendHistoryRequest {
  text: string
  mode?: string
  source?: string
  status?: string
  targetApp?: string
}

export interface AppendHistoryResult {
  saved: boolean
  skipped: boolean
  reason?: string
  item?: HistoryItem
}

export type PermissionKind = 'microphone' | 'accessibility' | 'input_monitoring'
export type PermissionState = 'granted' | 'denied' | 'not_determined' | 'restricted' | 'unknown'

export interface PermissionStatus {
  kind: PermissionKind
  state: PermissionState
  granted: boolean
  canPrompt: boolean
  description: string
  settingsUrl: string
}

export interface PermissionSummary {
  microphone: PermissionStatus
  accessibility: PermissionStatus
  inputMonitoring: PermissionStatus
  platform: string
  checkedAt: string
}
