import type { ServiceError, TaskRef } from './runtime'
import type { AudioDevice } from './speech'

export type SynthState = 'idle' | 'synthesizing' | 'completed' | 'canceled' | 'error'
export type PlayState = 'idle' | 'playing' | 'stopped' | 'error'

export interface TTSModelInfo {
  id: string
  version: string
  state: string
  sampleRate: number
  minSpeed: number
  maxSpeed: number
  defaultSpeed: number
  voiceCount: number
  languages: string[]
}

export interface TTSVoiceInfo {
  id: string
  modelId: string
  name: string
  language: string
  gender: string
  sampleRate: number
}

export interface TTSVoicesResult {
  installed: boolean
  models: TTSModelInfo[]
  voices: TTSVoiceInfo[]
  reason?: string
}

export interface SynthesizeRequest {
  text: string
  model?: string
  voice: string
  speed?: number
  deviceId?: string
}

export interface TTSProgressEvent {
  taskId: string
  synthState: SynthState
  playState: PlayState
  chunkIndex: number
  totalChunks: number
  playedBytes: number
  totalBytes: number
  sampleRate: number
  durationMs: number
  error?: ServiceError
}

export interface ExportWAVResult {
  taskId: string
  outputPath: string
  bytesWritten: number
  sampleRate: number
  channels: number
  durationMs: number
}

export interface SelectionTTSRequest {
  model?: string
  voice?: string
  speed?: number
  deviceId?: string
}

export interface SelectionTTSSnapshot {
  state: 'idle' | 'capturing' | 'speaking' | 'stopped' | 'blocked' | 'error'
  taskId?: string
  targetApp?: string
  targetBundleId?: string
  charCount: number
  previewText?: string
  clipboardRestored: boolean
  error?: ServiceError
  updatedAt: string
}

export type { AudioDevice, ServiceError, TaskRef }
