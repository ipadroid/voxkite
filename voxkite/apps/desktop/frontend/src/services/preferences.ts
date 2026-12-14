import { Call } from '@wailsio/runtime'
import type {
  AppendHistoryRequest,
  AppendHistoryResult,
  HistoryConfig,
  HistoryItem,
  PermissionKind,
  PermissionSummary,
  Preferences,
  VocabularyTerm
} from '@/types/preferences'

const SERVICE_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.PreferenceService'

export interface PreferenceBridge {
  getPreferences(): Promise<Preferences>
  savePreferences(prefs: Preferences): Promise<Preferences>
  listTerms(query: string): Promise<VocabularyTerm[]>
  upsertTerm(term: VocabularyTerm): Promise<VocabularyTerm>
  deleteTerm(id: string): Promise<void>
  toggleTerm(id: string, enabled: boolean): Promise<VocabularyTerm>
  getHistoryConfig(): Promise<HistoryConfig>
  setHistoryEnabled(enabled: boolean, clearExisting: boolean): Promise<HistoryConfig>
  setHistoryRetention(retentionDays: number, maxEntries: number): Promise<HistoryConfig>
  appendHistory(req: AppendHistoryRequest): Promise<AppendHistoryResult>
  searchHistory(query: string): Promise<HistoryItem[]>
  deleteHistoryItem(id: string): Promise<void>
  clearHistory(): Promise<void>
  getPermissions(): Promise<PermissionSummary>
  openSystemPermissionSettings(kind: PermissionKind): Promise<void>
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

export const wailsPreferenceBridge: PreferenceBridge = {
  getPreferences: () => callGo<Preferences>('GetPreferences'),
  savePreferences: (prefs) => callGo<Preferences>('SavePreferences', prefs),
  listTerms: (query) => callGo<VocabularyTerm[]>('ListTerms', query),
  upsertTerm: (term) => callGo<VocabularyTerm>('UpsertTerm', term),
  deleteTerm: (id) => callGo<void>('DeleteTerm', id),
  toggleTerm: (id, enabled) => callGo<VocabularyTerm>('ToggleTerm', id, enabled),
  getHistoryConfig: () => callGo<HistoryConfig>('GetHistoryConfig'),
  setHistoryEnabled: (enabled, clearExisting) =>
    callGo<HistoryConfig>('SetHistoryEnabled', enabled, clearExisting),
  setHistoryRetention: (retentionDays, maxEntries) =>
    callGo<HistoryConfig>('SetHistoryRetention', retentionDays, maxEntries),
  appendHistory: (req) => callGo<AppendHistoryResult>('AppendHistory', req),
  searchHistory: (query) => callGo<HistoryItem[]>('SearchHistory', query),
  deleteHistoryItem: (id) => callGo<void>('DeleteHistoryItem', id),
  clearHistory: () => callGo<void>('ClearHistory'),
  getPermissions: () => callGo<PermissionSummary>('GetPermissions'),
  openSystemPermissionSettings: (kind) => callGo<void>('OpenSystemPermissionSettings', kind)
}

let activeBridge: PreferenceBridge = wailsPreferenceBridge

export function setPreferenceBridge(bridge: PreferenceBridge): void {
  activeBridge = bridge
}

export function getPreferenceBridge(): PreferenceBridge {
  return activeBridge
}
