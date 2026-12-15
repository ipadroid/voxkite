import { Call, Dialogs, Events } from '@wailsio/runtime'
import type {
  AudioDevice,
  ExportWAVResult,
  SynthesizeRequest,
  TTSProgressEvent,
  TTSVoicesResult,
  TaskRef
} from '@/types/synthesis'

const SYNTHESIS_SERVICE_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.SynthesisService'

export interface SynthesisBridge {
  listVoices(modelId: string): Promise<TTSVoicesResult>
  listOutputDevices(): Promise<AudioDevice[]>
  selectOutputDevice(id: string): Promise<void>
  synthesizeAndPlay(req: SynthesizeRequest): Promise<TaskRef>
  cancelSynthesis(taskId: string): Promise<void>
  stopPlayback(taskId: string): Promise<void>
  exportWAV(req: SynthesizeRequest, outPath: string): Promise<ExportWAVResult>
  pickExportWavPath(defaultFilename: string): Promise<string>
  onProgress(handler: (ev: TTSProgressEvent) => void): () => void
}

function isWailsRuntimeAvailable(): boolean {
  return typeof window !== 'undefined' && Boolean((window as Record<string, unknown>)._wails)
}

async function callSynthesis<T>(method: string, ...args: unknown[]): Promise<T> {
  if (!isWailsRuntimeAvailable()) {
    throw new Error('Wails runtime is not available in current environment')
  }
  return Call.ByName(`${SYNTHESIS_SERVICE_FQN}.${method}`, ...args)
}

function subscribe<T>(eventName: string, handler: (payload: T) => void): () => void {
  if (!isWailsRuntimeAvailable()) {
    return () => {}
  }
  const off = Events.On(eventName, (ev: { data?: T }) => {
    handler((ev?.data ?? ev) as T)
  })
  return typeof off === 'function' ? off : () => {}
}

export const wailsSynthesisBridge: SynthesisBridge = {
  listVoices: (modelId: string) => callSynthesis<TTSVoicesResult>('ListVoices', modelId),
  listOutputDevices: () => callSynthesis<AudioDevice[]>('ListOutputDevices'),
  selectOutputDevice: (id: string) => callSynthesis<void>('SelectOutputDevice', id),
  synthesizeAndPlay: (req: SynthesizeRequest) => callSynthesis<TaskRef>('SynthesizeAndPlay', req),
  cancelSynthesis: (taskId: string) => callSynthesis<void>('CancelSynthesis', taskId),
  stopPlayback: async (taskId) => {
    await callSynthesis<boolean>('StopPlaybackForTask', taskId)
  },
  exportWAV: (req: SynthesizeRequest, outPath: string) =>
    callSynthesis<ExportWAVResult>('ExportWAV', req, outPath),
  async pickExportWavPath(defaultFilename: string): Promise<string> {
    if (!isWailsRuntimeAvailable()) {
      throw new Error('Wails runtime is not available')
    }
    const target = await Dialogs.SaveFile({
      Title: '导出 WAV 音频',
      Filename: defaultFilename
    })
    return target ?? ''
  },
  onProgress: (handler) => subscribe<TTSProgressEvent>('tts.progress', handler)
}

let activeBridge: SynthesisBridge = wailsSynthesisBridge

export function setSynthesisBridge(bridge: SynthesisBridge): void {
  activeBridge = bridge
}

export function getSynthesisBridge(): SynthesisBridge {
  return activeBridge
}
