import { defineStore } from 'pinia'
import { ref } from 'vue'
import { getSelectionTTSBridge } from '@/services/selectionTts'
import type { ServiceError } from '@/types/runtime'
import type { SelectionTTSRequest, SelectionTTSSnapshot } from '@/types/synthesis'

function toServiceError(err: unknown): ServiceError {
  if (err && typeof err === 'object' && 'code' in err && 'message' in err) {
    return err as ServiceError
  }
  const msg = err instanceof Error ? err.message : String(err)
  return { code: 'INTERNAL', message: msg, retryable: false }
}

function isTerminalSelectionState(state: SelectionTTSSnapshot['state']): boolean {
  return state === 'idle' || state === 'stopped' || state === 'error' || state === 'blocked'
}

function parseUpdatedAt(value?: string): number {
  if (!value) return 0
  const t = Date.parse(value)
  return Number.isNaN(t) ? 0 : t
}

export const useSelectionTtsStore = defineStore('selectionTts', () => {
  const snapshot = ref<SelectionTTSSnapshot>({
    state: 'idle',
    charCount: 0,
    clipboardRestored: false,
    updatedAt: ''
  })
  const busy = ref(false)
  const lastError = ref<ServiceError | null>(null)

  let unsub: (() => void) | null = null
  let speakSeq = 0

  // 统一顺序守卫（事件/响应/刷新共用）：时间戳更旧者拒绝；同 task 已终态后迟到的
  // capturing/speaking 不得复活；当前 task 进行中时其它 task 的事件一律忽略。
  // 成功应用的快照同步 lastError（有错置错、无错清除，含托盘触发路径）。
  function applySnapshot(next: SelectionTTSSnapshot): boolean {
    const cur = snapshot.value
    const nextTime = parseUpdatedAt(next.updatedAt)
    const curTime = parseUpdatedAt(cur.updatedAt)
    if (nextTime > 0 && curTime > 0 && nextTime < curTime) return false
    if (next.taskId && cur.taskId) {
      if (next.taskId === cur.taskId) {
        if (isTerminalSelectionState(cur.state) && (next.state === 'capturing' || next.state === 'speaking')) {
          return false
        }
      } else if (cur.state === 'speaking' || cur.state === 'capturing') {
        return false
      }
    }
    if (!next.taskId && cur.state === 'speaking' && next.state === 'idle' && nextTime <= curTime) {
      return false
    }
    snapshot.value = next
    lastError.value = next.error ?? null
    return true
  }

  function subscribeEvents() {
    if (unsub) return
    unsub = getSelectionTTSBridge().onStateChanged((snap) => {
      applySnapshot(snap)
    })
  }

  function disposeSubscription() {
    if (unsub) {
      unsub()
      unsub = null
    }
  }

  async function refreshState() {
    try {
      const latest = await getSelectionTTSBridge().getState()
      applySnapshot(latest)
    } catch {
      // 忽略预览环境无 runtime 时的拉取失败
    }
  }

  async function speakSelection(req: SelectionTTSRequest) {
    const seq = ++speakSeq
    lastError.value = null
    busy.value = true
    try {
      const result = await getSelectionTTSBridge().speakSelection(req)
      if (seq !== speakSeq) return
      applySnapshot(result)
    } catch (err) {
      if (seq === speakSeq) {
        lastError.value = toServiceError(err)
      }
    } finally {
      if (seq === speakSeq) {
        busy.value = false
      }
    }
  }

  async function stopSpeaking() {
    lastError.value = null
    const atCall = snapshot.value
    try {
      await getSelectionTTSBridge().stopSpeaking()
      // 旧停止不得把期间启动的新任务标为 stopped（后端亦按任务 ID 双重防护）。
      if (snapshot.value !== atCall) return
      snapshot.value = {
        ...snapshot.value,
        state: 'stopped'
      }
    } catch (err) {
      if (snapshot.value === atCall) lastError.value = toServiceError(err)
    }
  }

  return {
    snapshot,
    busy,
    lastError,
    subscribeEvents,
    disposeSubscription,
    refreshState,
    speakSelection,
    stopSpeaking
  }
})
