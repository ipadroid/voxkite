import type { CapabilityStatus } from './runtime'

export type TextMode = 'raw' | 'fast' | 'smart' | 'rewrite'

export interface StyleOption {
  value: string
  label: string
}

export interface RewriteCapabilities {
  defaultMode: TextMode
  modes: TextMode[]
  styles: StyleOption[]
  serviceConnected: boolean
  llmAvailable: boolean
  llmStatus: CapabilityStatus
  llmModelId?: string
  reason?: string
}

export interface ProcessTextRequest {
  taskId?: string
  text: string
  mode: TextMode
  style?: string
  purpose?: string
  vocabularyId?: string
  protectedTerms?: string[]
  timeoutMs?: number
}

export interface TextChange {
  ruleId: string
  startByte: number
  endByte: number
  before: string
  after: string
}

export interface ProcessTextResult {
  model?: string
  taskId: string
  requestedMode: TextMode
  actualMode: TextMode
  rawText: string
  normalizedText: string
  rewrittenText?: string
  selectedText: string
  changes?: TextChange[]
  warnings: string[]
  fallbackReason?: string
  llmInvoked: boolean
  durationMs: number
}
