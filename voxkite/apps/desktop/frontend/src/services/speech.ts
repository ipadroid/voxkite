import { Call, Dialogs, Events } from '@wailsio/runtime'
import type {
  ASRTextEvent,
  AudioDevice,
  AudioLevelEvent,
  PermissionStatus,
  RealtimeStartRequest,
  TaskProgressEvent,
  TaskRef,
  TranscribeFileRequest,
  TranscribeFileResult
} from '@/types/speech'

const AUDIO_SERVICE_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.AudioService'
const SPEECH_SERVICE_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.SpeechService'

export interface SpeechBridge {
  listInputDevices(): Promise<AudioDevice[]>
  selectInputDevice(id: string): Promise<void>
  getPermissionStatus(): Promise<PermissionStatus>
  startMicTest(): Promise<TaskRef>
  stopMicTest(): Promise<void>
  startRealtime(req: RealtimeStartRequest): Promise<TaskRef>
  stopRealtime(sessionId: string): Promise<ASRTextEvent>
  cancelRealtime(sessionId: string): Promise<void>
  transcribeFile(req: TranscribeFileRequest): Promise<TaskRef>
  cancelFileTask(taskId: string): Promise<void>
  getFileTaskResult(taskId: string): Promise<TranscribeFileResult>
  exportText(path: string, content: string): Promise<void>
  pickAudioFile(): Promise<string>
  pickExportTxtPath(defaultFilename: string): Promise<string>
  onAudioLevel(handler: (ev: AudioLevelEvent) => void): () => void
  onASRPartial(handler: (ev: ASRTextEvent) => void): () => void
  onASRFinal(handler: (ev: ASRTextEvent) => void): () => void
  onASRCompleted(handler: (ev: ASRTextEvent) => void): () => void
  onTaskUpdated(handler: (ev: TaskProgressEvent) => void): () => void
  onTaskFailed(handler: (ev: TaskProgressEvent) => void): () => void
}

function isWailsRuntimeAvailable(): boolean {
  return typeof window !== 'undefined' && Boolean((window as Record<string, unknown>)._wails)
}

async function callAudio<T>(method: string, ...args: unknown[]): Promise<T> {
  if (!isWailsRuntimeAvailable()) {
    throw new Error('Wails runtime is not available in current environment')
  }
  return Call.ByName(`${AUDIO_SERVICE_FQN}.${method}`, ...args)
}

async function callSpeech<T>(method: string, ...args: unknown[]): Promise<T> {
  if (!isWailsRuntimeAvailable()) {
    throw new Error('Wails runtime is not available in current environment')
  }
  return Call.ByName(`${SPEECH_SERVICE_FQN}.${method}`, ...args)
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

export const wailsSpeechBridge: SpeechBridge = {
  listInputDevices: () => callAudio<AudioDevice[]>('ListInputDevices'),
  selectInputDevice: (id: string) => callAudio<void>('SelectInputDevice', id),
  getPermissionStatus: () => callAudio<PermissionStatus>('GetPermissionStatus'),
  startMicTest: () => callAudio<TaskRef>('StartMicTest'),
  stopMicTest: () => callAudio<void>('StopMicTest'),
  startRealtime: (req: RealtimeStartRequest) => callSpeech<TaskRef>('StartRealtime', req),
  stopRealtime: (sessionId: string) => callSpeech<ASRTextEvent>('StopRealtime', sessionId),
  cancelRealtime: (sessionId: string) => callSpeech<void>('CancelRealtime', sessionId),
  transcribeFile: (req: TranscribeFileRequest) => callSpeech<TaskRef>('TranscribeFile', req),
  cancelFileTask: (taskId: string) => callSpeech<void>('CancelFileTask', taskId),
  getFileTaskResult: (taskId: string) => callSpeech<TranscribeFileResult>('GetFileTaskResult', taskId),
  exportText: (path: string, content: string) => callSpeech<void>('ExportText', path, content),
  async pickAudioFile(): Promise<string> {
    if (!isWailsRuntimeAvailable()) {
      throw new Error('Wails runtime is not available')
    }
    const picked = await Dialogs.OpenFile({
      Title: '选择本地 WAV 音频文件',
      CanChooseFiles: true,
      AllowsMultipleSelection: false,
      Filters: [{ DisplayName: 'WAV Audio (*.wav)', Pattern: '*.wav' }]
    })
    return Array.isArray(picked) ? picked[0] ?? '' : picked ?? ''
  },
  async pickExportTxtPath(defaultFilename: string): Promise<string> {
    if (!isWailsRuntimeAvailable()) {
      throw new Error('Wails runtime is not available')
    }
    const target = await Dialogs.SaveFile({
      Title: '导出识别文本',
      Filename: defaultFilename
    })
    return target ?? ''
  },
  onAudioLevel: (h) => subscribe<AudioLevelEvent>('audio.level', h),
  onASRPartial: (h) => subscribe<ASRTextEvent>('asr.partial', h),
  onASRFinal: (h) => subscribe<ASRTextEvent>('asr.final', h),
  onASRCompleted: (h) => subscribe<ASRTextEvent>('asr.completed', h),
  onTaskUpdated: (h) => subscribe<TaskProgressEvent>('task.updated', h),
  onTaskFailed: (h) => subscribe<TaskProgressEvent>('task.failed', h)
}

let activeBridge: SpeechBridge = wailsSpeechBridge

export function setSpeechBridge(bridge: SpeechBridge): void {
  activeBridge = bridge
}

export function getSpeechBridge(): SpeechBridge {
  return activeBridge
}
