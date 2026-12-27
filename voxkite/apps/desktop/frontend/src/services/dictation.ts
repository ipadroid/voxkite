import { Call, Events } from '@wailsio/runtime'
import {
  EVENT_DICTATION_STATE,
  type DictationConfigView,
  type DictationSessionSnapshot,
  type HotkeyConfig,
  type HotkeyConflict,
  type HotkeyUpdateRequest,
  type HotkeyUpdateResult,
  type VoiceCommands,
  type WakeStatus,
  type VoicePhrases,
  type VoicePhraseConfig,
  type TaskRef
} from '@/types/dictation'

const SERVICE_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.DictationService'

export interface DictationBridge {
  getVoicePhrases?(): Promise<VoicePhraseConfig>
  setVoicePhrases?(phrases: VoicePhrases): Promise<VoicePhraseConfig>
  getWakeStatus?(): Promise<WakeStatus>
  setWakeEnabled?(enabled: boolean): Promise<WakeStatus>
  installWakeModel?(): Promise<WakeStatus>
  cancelWakeInstall?(): Promise<WakeStatus>
  onWakeStatus?(handler: (status: WakeStatus) => void): () => void
  getState(): Promise<DictationSessionSnapshot>
  getConfig(): Promise<DictationConfigView>
  checkHotkeyConflicts(cfg: HotkeyConfig): Promise<HotkeyConflict[]>
  updateHotkey(req: HotkeyUpdateRequest): Promise<HotkeyUpdateResult>
  updateMode(mode: string): Promise<void>
  startManual(): Promise<TaskRef>
  stopManual(): Promise<DictationSessionSnapshot>
  cancel(): Promise<void>
  copyLastResult(): Promise<string>
  setVoiceCommands?(language: VoiceCommands): Promise<void>
  setHudStyle?(style: string): Promise<void>
  previewHud(state: string): Promise<DictationSessionSnapshot>
  hideHudPreview(): Promise<void>
  /** 可选桥接：快捷键录入期间隔离全局触发；缺失时调用方必须明确失败，不得假成功。 */
  setShortcutCapture?(active: boolean): Promise<void>
  onDictationState(handler: (snap: DictationSessionSnapshot) => void): () => void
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

export const wailsDictationBridge: DictationBridge = {
  getVoicePhrases: () => callGo<VoicePhraseConfig>('GetVoicePhrases'),
  setVoicePhrases: (phrases) => callGo<VoicePhraseConfig>('SetVoicePhrases', phrases),
  getWakeStatus: () => callGo<WakeStatus>('GetWakeStatus'),
  setWakeEnabled: (enabled) => callGo<WakeStatus>('SetWakeEnabled', enabled),
  installWakeModel: () => callGo<WakeStatus>('InstallWakeModel'),
  cancelWakeInstall: () => callGo<WakeStatus>('CancelWakeInstall'),
  onWakeStatus(handler) {
    if (!isWailsRuntimeAvailable()) return () => {}
    return Events.On('dictation.wake', (ev: { data?: WakeStatus }) => {
      if (ev.data) handler(ev.data)
    })
  },
  getState: () => callGo<DictationSessionSnapshot>('GetState'),
  getConfig: () => callGo<DictationConfigView>('GetConfig'),
  checkHotkeyConflicts: (cfg) => callGo<HotkeyConflict[]>('CheckHotkeyConflicts', cfg),
  updateHotkey: (req) => callGo<HotkeyUpdateResult>('UpdateHotkey', req),
  updateMode: (mode) => callGo<void>('UpdateMode', mode),
  startManual: () => callGo<TaskRef>('StartManual'),
  stopManual: () => callGo<DictationSessionSnapshot>('StopManual'),
  cancel: () => callGo<void>('Cancel'),
  copyLastResult: () => callGo<string>('CopyLastResult'),
  setVoiceCommands: (language) => callGo<void>('SetVoiceCommands', language),
  setHudStyle: (style) => callGo<void>('SetHUDStyle', style),
  previewHud: (state) => callGo<DictationSessionSnapshot>('PreviewHUD', state),
  hideHudPreview: () => callGo<void>('HideHUDPreview'),
  setShortcutCapture: (active) => callGo<void>('SetShortcutCapture', active),
  onDictationState(handler) {
    if (!isWailsRuntimeAvailable()) {
      return () => {}
    }
    const off = Events.On(EVENT_DICTATION_STATE, (ev: { data?: DictationSessionSnapshot }) => {
      handler((ev?.data ?? ev) as DictationSessionSnapshot)
    })
    return typeof off === 'function' ? off : () => {}
  }
}

let activeBridge: DictationBridge = wailsDictationBridge

export function setDictationBridge(bridge: DictationBridge) {
  activeBridge = bridge
}

export function getDictationBridge(): DictationBridge {
  return activeBridge
}
