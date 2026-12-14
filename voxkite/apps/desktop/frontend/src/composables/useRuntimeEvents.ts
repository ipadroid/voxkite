import { onMounted, onUnmounted } from 'vue'
import { useRouter } from 'vue-router'
import { getRuntimeBridge } from '@/services/runtime'
import { useRuntimeStore } from '@/stores/runtime'
import {
  EVENT_DESKTOP_NAVIGATE,
  EVENT_DESKTOP_OPEN_SERVICE_DIALOG,
  EVENT_RUNTIME_STATUS,
  type RuntimeSnapshot
} from '@/types/runtime'

export function useRuntimeEvents() {
  const store = useRuntimeStore()
  const router = useRouter()
  const unsubs: Array<() => void> = []

  onMounted(() => {
    const bridge = getRuntimeBridge()
    unsubs.push(
      bridge.onEvent<RuntimeSnapshot>(EVENT_RUNTIME_STATUS, (payload) => {
        void store.handleStatusEvent(payload)
      })
    )
    unsubs.push(
      bridge.onEvent<string>(EVENT_DESKTOP_NAVIGATE, (path) => {
        if (typeof path === 'string' && path.startsWith('/')) {
          void router.push(path)
        }
      })
    )
    unsubs.push(
      bridge.onEvent<boolean>(EVENT_DESKTOP_OPEN_SERVICE_DIALOG, () => {
        store.openServiceDialog()
      })
    )
    void store.refreshSnapshot()
  })

  onUnmounted(() => {
    while (unsubs.length > 0) {
      const off = unsubs.pop()
      off?.()
    }
  })
}
