import { Call } from '@wailsio/runtime'
import type { AppProfile, ResolvedProfile } from '@/types/dictation'

const PROFILE_SERVICE_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.ProfileService'

export interface ProfileBridge {
  listProfiles(): Promise<AppProfile[]>
  upsertProfile(profile: AppProfile): Promise<AppProfile>
  deleteProfile(id: string): Promise<void>
  toggleProfile(id: string, enabled: boolean): Promise<AppProfile>
  resolveActiveTarget(): Promise<ResolvedProfile>
}

function isWailsRuntimeAvailable(): boolean {
  return typeof window !== 'undefined' && Boolean((window as Record<string, unknown>)._wails)
}

async function callProfile<T>(method: string, ...args: unknown[]): Promise<T> {
  if (!isWailsRuntimeAvailable()) {
    throw new Error('Wails runtime is not available in current environment')
  }
  return Call.ByName(`${PROFILE_SERVICE_FQN}.${method}`, ...args)
}

export const wailsProfileBridge: ProfileBridge = {
  listProfiles: () => callProfile<AppProfile[]>('ListProfiles'),
  upsertProfile: (profile) => callProfile<AppProfile>('UpsertProfile', profile),
  deleteProfile: (id) => callProfile<void>('DeleteProfile', id),
  toggleProfile: (id, enabled) => callProfile<AppProfile>('ToggleProfile', id, enabled),
  resolveActiveTarget: () => callProfile<ResolvedProfile>('ResolveActiveTarget')
}

let activeBridge: ProfileBridge = wailsProfileBridge

export function setProfileBridge(bridge: ProfileBridge): void {
  activeBridge = bridge
}

export function getProfileBridge(): ProfileBridge {
  return activeBridge
}
