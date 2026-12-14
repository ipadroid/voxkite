import { Call } from '@wailsio/runtime'
import type {
  CosineSimilarityResult,
  DeveloperServiceInfo,
  DiagnosticsReport,
  EmbeddingEncodeRequest,
  EmbeddingEncodeResult,
  EndpointInfo,
  TokenSummary
} from '@/types/developer'

const SERVICE_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.DeveloperService'

export interface DeveloperBridge {
  getEndpointInfo(): Promise<EndpointInfo>
  setExternalAccess(enabled: boolean): Promise<EndpointInfo>
  setServicePort(port: number): Promise<DeveloperServiceInfo>
  getTokenSummary(): Promise<TokenSummary>
  rotateTokens(): Promise<TokenSummary>
  copyToken(scope: 'inference' | 'admin'): Promise<string>
  encodeEmbedding(req: EmbeddingEncodeRequest): Promise<EmbeddingEncodeResult>
  computeCosineSimilarity(
    vecA: number[],
    vecB: number[],
    spaceA: string,
    spaceB: string
  ): Promise<CosineSimilarityResult>
  buildDiagnosticsPreview(): Promise<DiagnosticsReport>
  exportRedactedDiagnostics(outPath: string): Promise<string>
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

export const wailsDeveloperBridge: DeveloperBridge = {
  getEndpointInfo: () => callGo<EndpointInfo>('GetEndpointInfo'),
  setExternalAccess: (enabled: boolean) => callGo<EndpointInfo>('SetExternalAccess', enabled),
  setServicePort: (port: number) => callGo<DeveloperServiceInfo>('SetServicePort', port),
  getTokenSummary: () => callGo<TokenSummary>('GetTokenSummary'),
  rotateTokens: () => callGo<TokenSummary>('RotateTokens'),
  copyToken: (scope: 'inference' | 'admin') => callGo<string>('CopyToken', scope),
  encodeEmbedding: (req: EmbeddingEncodeRequest) =>
    callGo<EmbeddingEncodeResult>('EncodeEmbedding', req),
  computeCosineSimilarity: (vecA: number[], vecB: number[], spaceA: string, spaceB: string) =>
    callGo<CosineSimilarityResult>('ComputeCosineSimilarity', vecA, vecB, spaceA, spaceB),
  buildDiagnosticsPreview: () => callGo<DiagnosticsReport>('BuildDiagnosticsPreview'),
  exportRedactedDiagnostics: (outPath: string) =>
    callGo<string>('ExportRedactedDiagnostics', outPath)
}

let activeBridge: DeveloperBridge = wailsDeveloperBridge

export function setDeveloperBridge(bridge: DeveloperBridge): void {
  activeBridge = bridge
}

export function getDeveloperBridge(): DeveloperBridge {
  return activeBridge
}
