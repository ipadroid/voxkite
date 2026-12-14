import { Call, Events } from '@wailsio/runtime'
import type { SelectionTTSRequest, SelectionTTSSnapshot } from '@/types/synthesis'

const SELECTION_TTS_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.SelectionTTSService'

export interface SelectionTTSBridge {
  speakSelection(req: SelectionTTSRequest): Promise<SelectionTTSSnapshot>
  stopSpeaking(): Promise<void>
  getState(): Promise<SelectionTTSSnapshot>
  onStateChanged(handler: (snap: SelectionTTSSnapshot) => void): () => void
}

function isWailsRuntimeAvailable(): boolean {
  return typeof window !== 'undefined' && Boolean((window as Record<string, unknown>)._wails)
}

async function callSelectionTTS<T>(method: string, ...args: unknown[]): Promise<T> {
  if (!isWailsRuntimeAvailable()) {
    throw new Error('Wails runtime is not available in current environment')
  }
  return Call.ByName(`${SELECTION_TTS_FQN}.${method}`, ...args)
}

export const wailsSelectionTTSBridge: SelectionTTSBridge = {
  speakSelection: (req) => callSelectionTTS<SelectionTTSSnapshot>('SpeakSelection', req),
  stopSpeaking: () => callSelectionTTS<void>('StopSpeaking'),
  getState: () => callSelectionTTS<SelectionTTSSnapshot>('GetState'),
  onStateChanged(handler) {
    if (!isWailsRuntimeAvailable()) {
      return () => {}
    }
    const off = Events.On('selection_tts.state', (ev: { data?: SelectionTTSSnapshot }) => {
      handler((ev?.data ?? ev) as SelectionTTSSnapshot)
    })
    return typeof off === 'function' ? off : () => {}
  }
}

let activeBridge: SelectionTTSBridge = wailsSelectionTTSBridge

export function setSelectionTTSBridge(bridge: SelectionTTSBridge): void {
  activeBridge = bridge
}

export function getSelectionTTSBridge(): SelectionTTSBridge {
  return activeBridge
}
