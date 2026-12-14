import { Call, Events } from '@wailsio/runtime'
import type { CapabilitySet, ReleaseIdleResult, RuntimeSnapshot } from '@/types/runtime'

const SERVICE_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.RuntimeService'

export interface RuntimeBridge {
  connect(): Promise<RuntimeSnapshot>
  connectOrStart(externalAccess: boolean): Promise<RuntimeSnapshot>
  snapshot(): Promise<RuntimeSnapshot>
  capabilities(): Promise<CapabilitySet>
  startManaged(externalAccess: boolean): Promise<RuntimeSnapshot>
  stopManaged(): Promise<RuntimeSnapshot>
  forceStopManaged(): Promise<RuntimeSnapshot>
  restartManaged(): Promise<RuntimeSnapshot>
  releaseIdleModels(): Promise<ReleaseIdleResult>
  getKeepModelsResident(): Promise<boolean>
  setKeepModelsResident(keep: boolean): Promise<RuntimeSnapshot>
  onEvent<T = unknown>(eventName: string, handler: (payload: T) => void): () => void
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

export const wailsRuntimeBridge: RuntimeBridge = {
  connect: () => callGo<RuntimeSnapshot>('Connect'),
  connectOrStart: (externalAccess: boolean) => callGo<RuntimeSnapshot>('ConnectOrStart', externalAccess),
  snapshot: () => callGo<RuntimeSnapshot>('Snapshot'),
  capabilities: () => callGo<CapabilitySet>('Capabilities'),
  startManaged: (externalAccess: boolean) => callGo<RuntimeSnapshot>('StartManaged', externalAccess),
  stopManaged: () => callGo<RuntimeSnapshot>('StopManaged'),
  forceStopManaged: () => callGo<RuntimeSnapshot>('ForceStopManaged'),
  restartManaged: () => callGo<RuntimeSnapshot>('RestartManaged'),
  releaseIdleModels: () => callGo<ReleaseIdleResult>('ReleaseIdleModels'),
  getKeepModelsResident: () => callGo<boolean>('GetKeepModelsResident'),
  setKeepModelsResident: (keep) => callGo<RuntimeSnapshot>('SetKeepModelsResident', keep),
  onEvent<T>(eventName: string, handler: (payload: T) => void): () => void {
    if (!isWailsRuntimeAvailable()) {
      return () => {}
    }
    const off = Events.On(eventName, (ev: { data?: T }) => {
      handler((ev?.data ?? ev) as T)
    })
    return typeof off === 'function' ? off : () => {}
  }
}

let activeBridge: RuntimeBridge = wailsRuntimeBridge

export function setRuntimeBridge(bridge: RuntimeBridge): void {
  activeBridge = bridge
}

export function getRuntimeBridge(): RuntimeBridge {
  return activeBridge
}
