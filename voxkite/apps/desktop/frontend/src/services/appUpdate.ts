import { onMounted, onUnmounted, ref } from 'vue'
import { Call, Events } from '@wailsio/runtime'

export interface AppUpdateStatus {
  version: string
  build: string
  channel: string
  commit?: string
  arch: string
  automatic: boolean
  configured: boolean
  state: string
  checkedAt?: string
  notify: boolean
  canOpen: boolean
  release?: {version:string; build:number; download_bytes:number; notes:string; expiresAt?:string}
}

const service = 'github.com/ipadroid/voxkite/apps/desktop/services.AppUpdateService.'

// Neither the renderer nor a remote notice supplies an address, key or path.
export const appUpdates = {
  status: () => Call.ByName(service + 'GetUpdateStatus') as Promise<AppUpdateStatus>,
  check: () => Call.ByName(service + 'CheckForUpdates') as Promise<AppUpdateStatus>,
  automatic: (value: boolean) => Call.ByName(service + 'SetAutomaticChecks', value) as Promise<AppUpdateStatus>,
  remind: () => Call.ByName(service + 'RemindLater') as Promise<AppUpdateStatus>,
  open: () => Call.ByName(service + 'OpenReleasePage') as Promise<void>
}

// Reading a snapshot never causes a check. Subscribe before reading so a
// background completion cannot be replaced by an earlier initial response.
export function useAppUpdate() {
  const status = ref<AppUpdateStatus>()
  const unreadable = ref(false)
  let off: (() => void) | undefined
  let revision = 0
  onMounted(async () => {
    if (typeof window === 'undefined' || !(window as Record<string, unknown>)._wails) return
    const initial = ++revision
    try {
      off = Events.On('app.update', (ev: { data?: AppUpdateStatus }) => {
        if (!ev.data) return
        revision++
        unreadable.value = false
        status.value = ev.data
      })
      const snapshot = await appUpdates.status()
      if (revision === initial) status.value = snapshot
    } catch {
      if (revision === initial) unreadable.value = true
    }
  })
  onUnmounted(() => { revision++; off?.() })
  return { status, unreadable }
}
