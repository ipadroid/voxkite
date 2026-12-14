export interface LearningConfig {
  autoLearnEnabled: boolean
  contextAwareEnabled: boolean
  maxEntries: number
  maxCandidates: number
  retentionDays: number
  minOccurrences: number
  updatedAt?: string
}

export interface LearningCandidate {
  id: string
  original: string
  corrected: string
  sourceApp: string
  bundleId?: string
  occurrences: number
  firstSeenAt: string
  lastSeenAt: string
  expiresAt: string
}

export interface LearnedTerm {
  id: string
  vocabTermId?: string
  original: string
  corrected: string
  sourceApp: string
  bundleId?: string
  occurrences: number
  enabled: boolean
  autoPromoted: boolean
  adoptedAt: string
  expiresAt: string
}

export interface LearningState {
  config: LearningConfig
  candidates: LearningCandidate[]
  learned: LearnedTerm[]
  revokedCount: number
  updatedAt: string
}

export interface ContextPacket {
  allowed: boolean
  sourceApp: string
  bundleId?: string
  untrustedData?: string
  formattedBlock?: string
  truncated: boolean
  blockedReason?: string
}

export interface ContextPreviewRequest {
  sampleText: string
}
