import { Call, Events } from '@wailsio/runtime'
import type {
  ContextPacket,
  ContextPreviewRequest,
  LearnedTerm,
  LearningConfig,
  LearningState
} from '@/types/learning'

const LEARNING_SERVICE_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.LearningService'

export interface LearningBridge {
  getState(): Promise<LearningState>
  updateConfig(cfg: LearningConfig): Promise<LearningConfig>
  setAutoLearnEnabled(enabled: boolean): Promise<LearningState>
  setContextAwareEnabled(enabled: boolean): Promise<LearningState>
  adoptCandidate(candidateId: string): Promise<LearnedTerm>
  dismissCandidate(candidateId: string): Promise<void>
  toggleLearnedTerm(id: string, enabled: boolean): Promise<LearnedTerm>
  revokeLearnedTerm(id: string): Promise<void>
  clearAll(): Promise<void>
  previewControlledContext(req: ContextPreviewRequest): Promise<ContextPacket>
  onLearningUpdated(cb: (state: LearningState) => void): () => void
}

function isWailsRuntimeAvailable(): boolean {
  return typeof window !== 'undefined' && Boolean((window as Record<string, unknown>)._wails)
}

async function callLearning<T>(method: string, ...args: unknown[]): Promise<T> {
  if (!isWailsRuntimeAvailable()) {
    throw new Error('Wails runtime is not available in current environment')
  }
  return Call.ByName(`${LEARNING_SERVICE_FQN}.${method}`, ...args)
}

export const wailsLearningBridge: LearningBridge = {
  getState: () => callLearning<LearningState>('GetState'),
  updateConfig: (cfg) => callLearning<LearningConfig>('UpdateConfig', cfg),
  setAutoLearnEnabled: (enabled) => callLearning<LearningState>('SetAutoLearnEnabled', enabled),
  setContextAwareEnabled: (enabled) =>
    callLearning<LearningState>('SetContextAwareEnabled', enabled),
  adoptCandidate: (candidateId) => callLearning<LearnedTerm>('AdoptCandidate', candidateId),
  dismissCandidate: (candidateId) => callLearning<void>('DismissCandidate', candidateId),
  toggleLearnedTerm: (id, enabled) => callLearning<LearnedTerm>('ToggleLearnedTerm', id, enabled),
  revokeLearnedTerm: (id) => callLearning<void>('RevokeLearnedTerm', id),
  clearAll: () => callLearning<void>('ClearAll'),
  previewControlledContext: (req) =>
    callLearning<ContextPacket>('PreviewControlledContext', req),
  onLearningUpdated: (cb) => {
    if (!isWailsRuntimeAvailable()) {
      return () => {}
    }
    return Events.On('learning.updated', (ev) => {
      if (ev?.data) {
        cb(ev.data as LearningState)
      }
    })
  }
}

let activeBridge: LearningBridge = wailsLearningBridge

export function setLearningBridge(bridge: LearningBridge): void {
  activeBridge = bridge
}

export function getLearningBridge(): LearningBridge {
  return activeBridge
}
