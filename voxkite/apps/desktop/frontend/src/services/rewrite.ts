import { Call } from '@wailsio/runtime'
import type { ProcessTextRequest, ProcessTextResult, RewriteCapabilities } from '@/types/rewrite'

const SERVICE_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.RewriteService'

export interface RewriteBridge {
  getCapabilities(): Promise<RewriteCapabilities>
  processText(req: ProcessTextRequest): Promise<ProcessTextResult>
  cancel(taskId: string): Promise<boolean>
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

export const wailsRewriteBridge: RewriteBridge = {
  getCapabilities: () => callGo<RewriteCapabilities>('GetCapabilities'),
  processText: (req: ProcessTextRequest) => callGo<ProcessTextResult>('ProcessText', req),
  cancel: (taskId: string) => callGo<boolean>('Cancel', taskId)
}

let activeBridge: RewriteBridge = wailsRewriteBridge

export function setRewriteBridge(bridge: RewriteBridge): void {
  activeBridge = bridge
}

export function getRewriteBridge(): RewriteBridge {
  return activeBridge
}
