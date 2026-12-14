import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import { getRewriteBridge } from '@/services/rewrite'
import type { ProcessTextResult, RewriteCapabilities, TextMode } from '@/types/rewrite'
import type { ServiceError } from '@/types/runtime'

export function createDefaultRewriteCapabilities(): RewriteCapabilities {
  return {
    defaultMode: 'fast',
    modes: ['raw', 'fast', 'smart', 'rewrite'],
    styles: [
      { value: '', label: '自然' },
      { value: 'formal', label: '正式' },
      { value: 'concise', label: '简洁' },
      { value: 'casual', label: '日常' }
    ],
    serviceConnected: false,
    llmAvailable: false,
    llmStatus: 'unknown',
    reason: '本地 AI 服务未连接'
  }
}

export const useRewriteStore = defineStore('rewrite', () => {
  const rawText = ref('')
  const mode = ref<TextMode>('fast')
  const style = ref('')
  const protectedTermsInput = ref('')
  const capabilities = ref<RewriteCapabilities>(createDefaultRewriteCapabilities())
  const result = ref<ProcessTextResult | null>(null)
  const viewVersion = ref<'selected' | 'raw'>('selected')
  const processing = ref(false)
  const currentTaskId = ref<string | null>(null)
  const error = ref<ServiceError | null>(null)
  // 结果与输入版本/任务 ID 绑定：编辑输入立即使旧结果失效，迟到响应不得覆盖当前输入。
  const inputVersion = ref(0)
  const resultInputVersion = ref<number | null>(null)
  const resultTaskId = ref<string | null>(null)
  let taskGeneration = 0
  function invalidateResult() {
    result.value = null
    resultInputVersion.value = null
    resultTaskId.value = null
    viewVersion.value = 'selected'
    error.value = null
  }

  watch(
    [rawText, mode, style, protectedTermsInput],
    () => {
      inputVersion.value += 1
      invalidateResult()
    },
    { flush: 'sync' }
  )

  const protectedTerms = computed(() =>
    protectedTermsInput.value
      .split(/[,，\n]/)
      .map((s) => s.trim())
      .filter(Boolean)
  )

  const displayedText = computed(() => {
    if (!result.value || resultInputVersion.value !== inputVersion.value) {
      return ''
    }
    if (viewVersion.value === 'raw') {
      return result.value.rawText
    }
    return result.value.selectedText
  })

  const hasFallback = computed(() =>
    Boolean(
      result.value &&
        resultInputVersion.value === inputVersion.value &&
        (result.value.fallbackReason || result.value.actualMode !== result.value.requestedMode)
    )
  )

  async function refreshCapabilities() {
    try {
      capabilities.value = await getRewriteBridge().getCapabilities()
    } catch {
      capabilities.value = createDefaultRewriteCapabilities()
    }
  }

  function setMode(next: TextMode) {
    mode.value = next
  }

  async function processText() {
    if (!rawText.value.trim() || processing.value) {
      return
    }
    const taskId = `text-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
    const submittedText = rawText.value
    const submittedVersion = inputVersion.value
    const generation = ++taskGeneration
    currentTaskId.value = taskId
    processing.value = true
    invalidateResult()

    const isCurrent = () =>
      generation === taskGeneration &&
      currentTaskId.value === taskId &&
      inputVersion.value === submittedVersion &&
      rawText.value === submittedText

    try {
      const res = await getRewriteBridge().processText({
        taskId,
        text: submittedText,
        mode: mode.value,
        style: mode.value === 'rewrite' ? style.value : undefined,
        protectedTerms: protectedTerms.value.length > 0 ? protectedTerms.value : undefined
      })
      if (!isCurrent()) {
        return
      }
      result.value = res
      resultInputVersion.value = submittedVersion
      resultTaskId.value = taskId
      viewVersion.value = 'selected'
    } catch (err) {
      if (isCurrent()) {
        error.value = normalizeRewriteError(err)
      } else if (
        generation + 1 === taskGeneration &&
        !currentTaskId.value &&
        inputVersion.value === submittedVersion
      ) {
        const failure = normalizeRewriteError(err)
        if (failure.code === 'CANCELLED' || failure.code === 'CANCELED') {
          error.value = failure
        }
      }
    } finally {
      // 旧任务的 finally 只能清理自身，不得破坏已开始的新任务。
      if (currentTaskId.value === taskId) {
        processing.value = false
        currentTaskId.value = null
      }
    }
  }

  async function cancelProcessing() {
    if (!processing.value || !currentTaskId.value) {
      return
    }
    const taskId = currentTaskId.value
    // 立即失效：取消后旧响应不得显示或复制，且用户可立即提交新任务。
    taskGeneration += 1
    processing.value = false
    currentTaskId.value = null
    const cancelledGeneration = taskGeneration
    const cancelledVersion = inputVersion.value
    try {
      await getRewriteBridge().cancel(taskId)
    } catch (err) {
      if (taskGeneration === cancelledGeneration && inputVersion.value === cancelledVersion) {
        error.value = normalizeRewriteError(err)
      }
    }
  }

  function showRawVersion() {
    if (result.value && resultInputVersion.value === inputVersion.value) {
      viewVersion.value = 'raw'
    }
  }

  function showProcessedVersion() {
    if (result.value && resultInputVersion.value === inputVersion.value) {
      viewVersion.value = 'selected'
    }
  }

  function clearInput() {
    if (currentTaskId.value) void cancelProcessing()
    rawText.value = ''
    invalidateResult()
  }

  return {
    rawText,
    mode,
    style,
    protectedTermsInput,
    protectedTerms,
    capabilities,
    result,
    viewVersion,
    displayedText,
    hasFallback,
    processing,
    currentTaskId,
    inputVersion,
    resultInputVersion,
    resultTaskId,
    error,
    refreshCapabilities,
    setMode,
    processText,
    cancelProcessing,
    showRawVersion,
    showProcessedVersion,
    clearInput
  }
})

function normalizeRewriteError(err: unknown): ServiceError {
  if (err && typeof err === 'object' && 'code' in err && 'message' in err) {
    const se = err as ServiceError
    return {
      code: String(se.code),
      message: String(se.message),
      retryable: Boolean(se.retryable),
      detail: se.detail ? String(se.detail) : undefined
    }
  }
  return {
    code: 'INTERNAL',
    message: err instanceof Error ? err.message : String(err),
    retryable: false
  }
}
