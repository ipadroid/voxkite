import type { CapabilitySet, ConnState, Ownership, ResourceSnapshot, ServiceError } from './runtime'

export type DeveloperTabId = 'service' | 'api' | 'embedding' | 'runtime' | 'diagnostics'

export type AccessMode = 'desktop_internal' | 'loopback_external' | 'disconnected'

export interface EndpointInfo {
  endpoint: string
  connState: ConnState
  ownership: Ownership
  externalAccess: boolean
  loopbackOnly: boolean
  preferredPort?: number
  actualPort?: number
  portFallbackNotice?: string
  accessMode: AccessMode
  accessSummary: string
  readOnlyReason?: string
}

export interface DeveloperServiceInfo {
  endpoint: EndpointInfo
  configuredPort: number
  preferredPort: number
  actualPort: number
  portFallbackNotice?: string
}

export interface TokenSummary {
  available: boolean
  inferenceMasked: string
  adminMasked: string
  tokenFileLabel: string
  canRotate: boolean
  restartRequired?: boolean
  notice?: string
}

export type EmbeddingProfile = 'raw-v1' | 'retrieval-query-v1' | 'retrieval-document-v1'

export interface EmbeddingEncodeRequest {
  model: string
  input: string[]
  profile: EmbeddingProfile
  dimensions?: number
}

export interface EmbeddingUsageInfo {
  promptTokens: number
  totalTokens: number
}

export interface EmbeddingVectorResult {
  inputIndex: number
  dimensions: number
  vectorPreview: number[]
  vector: number[]
  norm: number
}

export interface EmbeddingEncodeResult {
  resolvedModel: string
  version: string
  vectorSpaceId: string
  profile: string
  dimensions: number
  vectors: EmbeddingVectorResult[]
  usage?: EmbeddingUsageInfo
}

export interface CosineSimilarityResult {
  similarity: number
  vectorSpaceId: string
  dimensions: number
}

export interface SimilarityComparisonRow {
  text: string
  vectorSpaceId: string
  dimensions: number
  norm: number
  vectorPreview: number[]
  similarity: number | null
  error?: string
}

export interface DiagnosticsModelInfo {
  id: string
  version: string
  provider: string
  task: string
  verification: string
  state: string
  refCount: number
  errorCode?: string
}

export interface DiagnosticsReport {
  generatedAt: string
  appVersion: string
  os: string
  arch: string
  serviceVersion: string
  connState: ConnState
  ownership: Ownership
  externalAccess: boolean
  endpointSanitized: string
  healthy: boolean
  ready: boolean
  capabilities: CapabilitySet
  models: DiagnosticsModelInfo[]
  resources: ResourceSnapshot
  lastError?: ServiceError
  redactionPolicy: string
}

export type APISnippetLanguage = 'curl' | 'go' | 'python' | 'javascript'

export type APIEndpointKey =
  | 'transcriptions'
  | 'alignments'
  | 'speech'
  | 'normalize'
  | 'rewrite'
  | 'realtime'
  | 'embedding'
