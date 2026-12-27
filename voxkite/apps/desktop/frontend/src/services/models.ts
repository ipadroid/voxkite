import { Call, Events } from '@wailsio/runtime'
import type {
  InstallOperationRef,
  ModelActionResult,
  ModelDeleteResult,
  ModelDetail,
  ModelDirectoryInfo,
  ModelResidencyInfo,
  ModelViewItem,
  ReleaseIdleResult,
  ResourceOverview
} from '@/types/models'

const SERVICE_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.ModelService'

export interface CatalogSource {
  url: string
  defaultUrl: string
  active: number
  added: number
  pending: number
  external?: boolean
  manual?: boolean
  cacheRejected?: boolean
  restartService?: boolean
}

export interface ModelsBridge {
  getCatalogSource?(): Promise<CatalogSource>
  saveCatalogSource?(url: string): Promise<CatalogSource>
  refreshCatalog?(): Promise<CatalogSource>
  listCatalog(advanced: boolean): Promise<ModelViewItem[]>
  getModelDetail(id: string): Promise<ModelDetail>
  getModelStatus(id: string): Promise<ModelResidencyInfo>
  installModel(id: string, acceptedLicense: boolean): Promise<InstallOperationRef>
  cancelInstall(opID: string): Promise<void>
  setLocalParakeetEnabled?(enabled: boolean): Promise<void>
  loadModel(id: string): Promise<ModelActionResult>
  unloadModel(id: string): Promise<ModelActionResult>
  deleteModel(id: string): Promise<ModelDeleteResult>
  getResourceOverview(): Promise<ResourceOverview>
  releaseIdleModels(): Promise<ReleaseIdleResult>
  getModelDirectory(): Promise<ModelDirectoryInfo>
  setModelDirectory(dir: string): Promise<ModelDirectoryInfo>
  pickModelDirectory(): Promise<string>
  getAutoLoadModels(): Promise<string[]>
  setAutoLoadModel(id: string, enabled: boolean): Promise<string[]>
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

export const wailsModelsBridge: ModelsBridge = {
  getCatalogSource: () => callGo<CatalogSource>('GetCatalogSource'),
  saveCatalogSource: (url) => callGo<CatalogSource>('SaveCatalogSource', url),
  refreshCatalog: () => callGo<CatalogSource>('RefreshCatalog'),
  listCatalog: (advanced) => callGo<ModelViewItem[]>('ListCatalog', advanced),
  getModelDetail: (id) => callGo<ModelDetail>('GetModelDetail', id),
  getModelStatus: (id) => callGo<ModelResidencyInfo>('GetModelStatus', id),
  installModel: (id, acceptedLicense) =>
    callGo<InstallOperationRef>('InstallModel', id, acceptedLicense),
  cancelInstall: (opID) => callGo<void>('CancelInstall', opID),
  setLocalParakeetEnabled: (enabled) => callGo<void>('SetLocalParakeetEnabled', enabled),
  loadModel: (id) => callGo<ModelActionResult>('LoadModel', id),
  unloadModel: (id) => callGo<ModelActionResult>('UnloadModel', id),
  deleteModel: (id) => callGo<ModelDeleteResult>('DeleteModel', id),
  getResourceOverview: () => callGo<ResourceOverview>('GetResourceOverview'),
  releaseIdleModels: () => callGo<ReleaseIdleResult>('ReleaseIdleModels'),
  getModelDirectory: () => callGo<ModelDirectoryInfo>('GetModelDirectory'),
  setModelDirectory: (dir) => callGo<ModelDirectoryInfo>('SetModelDirectory', dir),
  pickModelDirectory: () => callGo<string>('PickModelDirectory'),
  getAutoLoadModels: () => callGo<string[]>('GetAutoLoadModels'),
  setAutoLoadModel: (id, enabled) => callGo<string[]>('SetAutoLoadModel', id, enabled),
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

let activeBridge: ModelsBridge = wailsModelsBridge

export function setModelsBridge(bridge: ModelsBridge): void {
  activeBridge = bridge
}

export function getModelsBridge(): ModelsBridge {
  return activeBridge
}
