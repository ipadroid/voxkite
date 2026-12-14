import type { ServiceError, TaskRef } from './runtime'

export type SpeechMode = 'raw' | 'fast' | 'smart' | 'rewrite'
export type SpeechTab = 'realtime' | 'file' | 'batch'
export type SubtitleFormat = 'txt' | 'md' | 'srt' | 'vtt'
export type BatchItemStatus = 'pending' | 'decoding' | 'transcribing' | 'completed' | 'failed' | 'canceled'
export type RealtimeState = 'idle' | 'starting' | 'recording' | 'finalizing' | 'completed' | 'canceled' | 'error'
export type FileTaskState = 'idle' | 'validating' | 'running' | 'completed' | 'canceled' | 'error'

export interface AudioDevice {
  id: string
  name: string
  isDefault: boolean
}

export interface PermissionStatus {
  microphone: 'granted' | 'denied' | 'unknown'
  detail?: string
}

export interface AudioLevelEvent {
  sessionId: string
  rms: number
  peak: number
  db: number
  bars: number[]
  overflowCount: number
  droppedBytes: number
}

export interface ASRSegment {
  segmentId: number
  revision: number
  startSample: number
  endSample: number
  startMs?: number
  endMs?: number
  text: string
  language?: string
}

export interface ASRTextEvent {
  sessionId: string
  taskId?: string
  generation: number
  kind: 'partial' | 'final' | 'completed' | 'canceled'
  revision: number
  segmentId: number
  text: string
  rawText?: string
  normalizedText?: string
  rewrittenText?: string
  selectedText?: string
  mode?: string
  startSample?: number
  endSample?: number
  segments?: ASRSegment[]
  warnings?: string[]
}

export interface TaskProgressEvent {
  taskId: string
  kind: string
  stage: string
  progress: number
  terminal: boolean
  message?: string
  error?: ServiceError
}

export interface RealtimeStartRequest {
  captionMode?: 'streaming' | 'segmented'
  captionStyle?: string
  captionFontSize?: number
  captionOpacity?: number
  captionLines?: number
  captions?: boolean
  deviceId: string
  model: string
  language: string
  mode: SpeechMode
  purpose?: string
}

export interface TranscribeFileRequest {
  filePath: string
  model: string
  language: string
  mode: SpeechMode
}

export interface TranscribeFileResult {
  taskId: string
  filePath: string
  rawText: string
  normalizedText?: string
  rewrittenText?: string
  selectedText: string
  mode: string
  segments: ASRSegment[]
  warnings: string[]
}

export interface BatchEnqueueRequest {
  filePaths: string[]
  model?: string
  language?: string
  mode?: SpeechMode
}

export interface BatchQueueItem {
  id: string
  filePath: string
  fileName: string
  fileSize: number
  model: string
  language?: string
  mode: SpeechMode
  status: BatchItemStatus
  progress: number
  decoded: boolean
  hasRealTimestamps: boolean
  result?: TranscribeFileResult
  error?: ServiceError
  createdAt: string
  updatedAt: string
}

export interface BatchQueueSnapshot {
  running: boolean
  maxConcurrency: number
  totalCount: number
  pendingCount: number
  activeCount: number
  completedCount: number
  failedCount: number
  canceledCount: number
  items: BatchQueueItem[]
  updatedAt: string
}

export interface SubtitleFormatResult {
  format: SubtitleFormat
  content: string
  hasRealTimestamps: boolean
  segmentCount: number
  warning?: string
}

export interface SubtitleExportResult {
  outputPath: string
  format: SubtitleFormat
  bytesWritten: number
  hasRealTimestamps: boolean
  warning?: string
}

export type { TaskRef }
