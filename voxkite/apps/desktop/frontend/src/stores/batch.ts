import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getBatchBridge } from '@/services/batch'
import { getSpeechBridge } from '@/services/speech'
import { usePreferenceStore } from '@/stores/preferences'
import { asrMessages } from '@/locales/asr'
import type { ServiceError } from '@/types/runtime'
import type {
  BatchQueueItem,
  BatchQueueSnapshot,
  SpeechMode,
  SubtitleFormat
} from '@/types/speech'

function toServiceError(err: unknown, fallbackCode = 'INTERNAL'): ServiceError {
  if (err && typeof err === 'object' && 'code' in err && 'message' in err) {
    return err as ServiceError
  }
  const msg = err instanceof Error ? err.message : String(err)
  return { code: fallbackCode, message: msg, retryable: false }
}

const emptyQueue = (): BatchQueueSnapshot => ({
  running: false,
  maxConcurrency: 1,
  totalCount: 0,
  pendingCount: 0,
  activeCount: 0,
  completedCount: 0,
  failedCount: 0,
  canceledCount: 0,
  items: [],
  updatedAt: ''
})

export const SUPPORTED_MEDIA_EXTENSIONS = ['.wav', '.mp3', '.m4a', '.flac', '.ogg', '.aac', '.mp4', '.mov', '.webm']

export type FileTextVariant = 'raw' | 'selected' | 'edited'

export interface FrozenFileSettings {
  model: string
  language: string
  mode: SpeechMode
}

/** 当前 ASR 语言消息（store 动作期取全局作用域，取不到时回退中文，避免影响无 i18n 替身环境）。 */
function currentAsrMessages() {
  try {
    const { locale } = useI18n({ useScope: 'global' })
    return locale.value === 'en' ? asrMessages.en : asrMessages['zh-CN']
  } catch {
    return asrMessages['zh-CN']
  }
}

export type ProcessingOutcome = 'raw-fallback' | 'fast-fallback' | 'normal'
export type RewriteOutcomeStatus = 'corrected' | 'rewritten' | 'unchanged' | 'adjusted' | null

export function normalizeSpeechMode(value: unknown): SpeechMode {
  return value === 'raw' || value === 'fast' || value === 'smart' || value === 'rewrite' ? value : 'fast'
}

export interface ProcessingClassification {
  outcome: ProcessingOutcome
  fallbackWarnings: string[]
}

/**
 * 后端回退警告前缀（internal/pipeline/rewrite.go 与 internal/transcript/assessment.go）：
 * post-processing failed: <CODE>、rewrite skipped: ...、no text processor is configured、
 * rewriter failed/returned empty text/output rejected、normalizer produced empty text。
 * 这些路径下 result.mode 仍是请求模式、整理稿等于原文，绝不能标为快速纠错。
 */
const RAW_FALLBACK_WARNING_PREFIXES = [
  'post-processing failed:',
  'rewrite skipped:',
  'no text processor is configured',
  'rewriter failed:',
  'rewriter returned empty text',
  'rewriter output rejected:',
  'normalizer produced empty text'
]

export function classifyProcessing(input: {
  requestedMode: string
  resultMode?: string
  warnings?: string[]
}): ProcessingClassification {
  const warnings = input.warnings ?? []
  const fallbackWarnings = warnings.filter((w) =>
    RAW_FALLBACK_WARNING_PREFIXES.some((p) => w.startsWith(p))
  )
  if (fallbackWarnings.length > 0) {
    return { outcome: 'raw-fallback', fallbackWarnings }
  }
  if (input.resultMode === 'fast' && input.requestedMode !== '' && input.requestedMode !== 'fast') {
    return { outcome: 'fast-fallback', fallbackWarnings }
  }
  return { outcome: 'normal', fallbackWarnings }
}

/**
 * 判断成功 Smart/Rewrite 的真实改写结果状态：
 * 仅在请求/实际模式为 smart 或 rewrite、未发生回退/告警、且存在真实 rewrittenText 证据时区分
 * 「已纠错/已润色」与「已检查，模型未修改文字」；失败、回退或无证据时返回 null。
 */
export function classifyRewriteOutcome(input: {
  requestedMode?: string
  resultMode?: string
  rawText?: string
  normalizedText?: string
  rewrittenText?: string
  selectedText?: string
  warnings?: string[]
}): RewriteOutcomeStatus {
  const requestedMode = input.requestedMode ?? ''
  const resultMode = input.resultMode ?? ''
  const effectiveMode = resultMode || requestedMode
  if (effectiveMode !== 'smart' && effectiveMode !== 'rewrite') return null

  const classification = classifyProcessing({
    requestedMode,
    resultMode,
    warnings: input.warnings
  })
  if (classification.outcome !== 'normal') return null

  const rewritten = input.rewrittenText?.trim() ?? ''
  if (!rewritten) return null

  const selected = input.selectedText?.trim() ?? ''
  if (selected && selected !== rewritten) {
    return 'adjusted'
  }

  const baseline = input.normalizedText?.trim() || input.rawText?.trim() || ''
  if (baseline && rewritten === baseline) {
    return 'unchanged'
  }
  return effectiveMode === 'rewrite' ? 'rewritten' : 'corrected'
}

export const useBatchStore = defineStore('batch', () => {
  const preferenceStore = usePreferenceStore()
  const queue = ref<BatchQueueSnapshot>(emptyQueue())
  const selectedItemId = ref('')
  const loading = ref(false)
  const exporting = ref(false)
  const lastError = ref<ServiceError | null>(null)
  const notice = ref('')

  // 文件区独立设置：默认自动语言，文字处理模式继承全局 defaultMode（缺省 Fast），不继承实时页临时选择。
  const preferredDefaultMode = computed<SpeechMode>(() =>
    normalizeSpeechMode(preferenceStore.preferences.textProcessing?.defaultMode)
  )
  const fileModel = ref('')
  const fileLanguage = ref('')
  const fileMode = ref<SpeechMode>(preferredDefaultMode.value)
  watch(preferredDefaultMode, (next, prev) => {
    if (next !== prev) {
      fileMode.value = next
    }
  })

  // 编辑副本：按稳定任务 ID 仅保存在当前会话内存，不落盘、不回写原文结果。
  const editDrafts = ref<Record<string, string>>({})

  let unsub: (() => void) | null = null
  let dropUnsub: (() => void) | null = null

  function freezeFileSettings(): FrozenFileSettings {
    return { model: fileModel.value, language: fileLanguage.value, mode: fileMode.value }
  }

  function rawTextOf(item: BatchQueueItem): string {
    const r = item.result
    if (!r) return ''
    return r.rawText || r.segments.map((s) => s.text).join('\n')
  }

  function selectedTextOf(item: BatchQueueItem): string {
    return item.result?.selectedText ?? rawTextOf(item)
  }

  function getEditDraft(item: BatchQueueItem): string {
    if (Object.prototype.hasOwnProperty.call(editDrafts.value, item.id)) {
      return editDrafts.value[item.id]
    }
    return selectedTextOf(item)
  }

  function setEditDraft(itemId: string, text: string) {
    editDrafts.value = { ...editDrafts.value, [itemId]: text }
  }

  function hasUnconfirmedDraft(item: BatchQueueItem): boolean {
    if (!Object.prototype.hasOwnProperty.call(editDrafts.value, item.id)) return false
    return editDrafts.value[item.id] !== selectedTextOf(item)
  }

  function getItemText(item: BatchQueueItem, variant: FileTextVariant): string {
    if (variant === 'raw') return rawTextOf(item)
    if (variant === 'edited') return getEditDraft(item)
    return selectedTextOf(item)
  }

  /**
   * 选中规则（单一路径）：空队列清空选中；单文件自动聚焦；多文件保持已有稳定选中，
   * 仅当选中已失效时才选首个新增或首个已完成项，迟到事件不覆盖手工切换。
   */
  function applyQueue(snap: BatchQueueSnapshot, selectNewIds: string[] = []) {
    queue.value = snap
    if (snap.items.length === 0) {
      selectedItemId.value = ''
      return
    }
    if (snap.items.length === 1) {
      selectedItemId.value = snap.items[0].id
      return
    }
    if (snap.items.some((i) => i.id === selectedItemId.value)) return
    const firstNew = selectNewIds.find((id) => snap.items.some((i) => i.id === id))
    if (firstNew) {
      selectedItemId.value = firstNew
      return
    }
    selectedItemId.value = snap.items.find((i) => i.status === 'completed')?.id ?? snap.items[0].id
  }

  function initEvents() {
    if (unsub) return
    unsub = getBatchBridge().onBatchUpdated((snap) => {
      applyQueue(snap)
    })
  }

  function disposeEvents() {
    if (unsub) {
      unsub()
      unsub = null
    }
  }

  function initFileDrop() {
    if (dropUnsub) return
    const bridge = getBatchBridge()
    if (typeof bridge.onFilesDropped !== 'function') return
    dropUnsub = bridge.onFilesDropped((paths) => {
      void handleDroppedPaths(paths)
    }) ?? null
  }

  function disposeFileDrop() {
    if (dropUnsub) {
      dropUnsub()
      dropUnsub = null
    }
  }

  async function refreshQueue() {
    loading.value = true
    try {
      const snap = await getBatchBridge().getQueue()
      applyQueue(snap)
    } catch (err) {
      lastError.value = toServiceError(err)
    } finally {
      loading.value = false
    }
  }

  function extensionOf(path: string): string {
    const m = /\.[^./\\]+$/.exec(path.trim())
    return m ? m[0].toLowerCase() : ''
  }

  /** 与选文件共用同一入队入口；不支持的扩展名在前端明确拒绝，其余保留后端校验。 */
  async function enqueuePaths(filePaths: string[], frozen: FrozenFileSettings = freezeFileSettings()) {
    lastError.value = null
    notice.value = ''
    const cleaned = filePaths.map((p) => p.trim()).filter(Boolean)
    const accepted = cleaned.filter((p) => SUPPORTED_MEDIA_EXTENSIONS.includes(extensionOf(p)))
    const rejected = cleaned
      .filter((p) => !SUPPORTED_MEDIA_EXTENSIONS.includes(extensionOf(p)))
      .map((p) => p.split(/[/\\]/).pop() ?? p)
    if (rejected.length > 0) {
      lastError.value = {
        code: 'UNSUPPORTED_FILE_TYPE',
        message: currentAsrMessages().rejectedFiles.replace('{names}', rejected.join('、')),
        retryable: false
      }
    }
    if (accepted.length === 0) return
    try {
      const beforeIds = new Set(queue.value.items.map((i) => i.id))
      const snap = await getBatchBridge().enqueueFiles({
        filePaths: accepted,
        model: frozen.model,
        language: frozen.language,
        mode: frozen.mode
      })
      const newIds = snap.items.filter((i) => !beforeIds.has(i.id)).map((i) => i.id)
      // 入队成功不清除已设置的 rejected 提示（lastError 保留到下一次动作）
      applyQueue(snap, newIds)
    } catch (err) {
      lastError.value = toServiceError(err)
    }
  }

  async function handleDroppedPaths(filePaths: string[]) {
    await enqueuePaths(filePaths)
  }

  async function pickAndEnqueue() {
    const frozen = freezeFileSettings()
    lastError.value = null
    notice.value = ''
    try {
      const files = await getBatchBridge().pickMediaFiles()
      if (!files.length) return
      await enqueuePaths(files, frozen)
    } catch (err) {
      lastError.value = toServiceError(err)
    }
  }

  async function cancelItem(itemId: string) {
    lastError.value = null
    try {
      await getBatchBridge().cancelItem(itemId)
    } catch (err) {
      lastError.value = toServiceError(err)
    }
  }

  async function cancelAll() {
    lastError.value = null
    try {
      await getBatchBridge().cancelAll()
    } catch (err) {
      lastError.value = toServiceError(err)
    }
  }

  async function retryItem(itemId: string) {
    lastError.value = null
    try {
      await getBatchBridge().retryItem(itemId)
      // 后端重试复用同一稳定任务 ID；不删除 editDrafts，保留未确认编辑稿。
      if (!queue.value.items.some((i) => i.id === itemId)) {
        selectedItemId.value = itemId
      }
    } catch (err) {
      lastError.value = toServiceError(err)
    }
  }

  async function removeItem(itemId: string) {
    lastError.value = null
    try {
      await getBatchBridge().removeItem(itemId)
      const nextDrafts = { ...editDrafts.value }
      delete nextDrafts[itemId]
      editDrafts.value = nextDrafts
      if (selectedItemId.value === itemId) selectedItemId.value = ''
    } catch (err) {
      lastError.value = toServiceError(err)
    }
  }

  async function clearCompleted() {
    lastError.value = null
    try {
      const snap = await getBatchBridge().clearCompleted()
      const alive = new Set(snap.items.map((i) => i.id))
      const nextDrafts: Record<string, string> = {}
      for (const [id, text] of Object.entries(editDrafts.value)) {
        if (alive.has(id)) nextDrafts[id] = text
      }
      editDrafts.value = nextDrafts
      applyQueue(snap)
    } catch (err) {
      lastError.value = toServiceError(err)
    }
  }

  async function exportItemText(item: BatchQueueItem, variant: FileTextVariant) {
    lastError.value = null
    notice.value = ''
    const content = getItemText(item, variant)
    if (!content.trim()) {
      lastError.value = {
        code: 'EMPTY_TEXT',
        message: currentAsrMessages().emptyText,
        retryable: false
      }
      return
    }
    const m = currentAsrMessages()
    const variantSuffix =
      variant === 'raw' ? m.exportSuffixRaw : variant === 'edited' ? m.exportSuffixEdited : m.exportSuffixSelected
    exporting.value = true
    try {
      const baseName = item.fileName.replace(/\.[^.]+$/, '') || item.id
      const bridge = getSpeechBridge()
      const savePath = await bridge.pickExportTxtPath(`${baseName}-${variantSuffix}.txt`)
      if (!savePath) return
      await bridge.exportText(savePath, content)
      notice.value = m.exported.replace('{variant}', variantSuffix).replace('{path}', savePath)
    } catch (err) {
      lastError.value = toServiceError(err)
    } finally {
      exporting.value = false
    }
  }

  /** 字幕/文本导出走后端原路径：txt/md/srt/vtt 均经 ExportItemSubtitle 按格式真实生成（md 不得降级为 TXT）。 */
  async function exportItem(item: BatchQueueItem, format: SubtitleFormat) {
    lastError.value = null
    notice.value = ''
    if ((format === 'srt' || format === 'vtt') && !item.hasRealTimestamps) {
      lastError.value = {
        code: 'TIMESTAMPS_UNAVAILABLE',
        message: currentAsrMessages().timestampsUnavailable,
        retryable: false
      }
      return
    }
    exporting.value = true
    try {
      const baseName = item.fileName.replace(/\.[^.]+$/, '') || item.id
      const savePath = await getBatchBridge().pickSubtitleSavePath(`${baseName}.${format}`)
      if (!savePath) return
      const res = await getBatchBridge().exportItemSubtitle(item.id, format, savePath)
      notice.value = res.warning
        ? `已导出到 ${res.outputPath}（${res.warning}）`
        : `已导出 ${format.toUpperCase()} 到 ${res.outputPath}`
    } catch (err) {
      lastError.value = toServiceError(err)
    } finally {
      exporting.value = false
    }
  }

  return {
    queue,
    selectedItemId,
    loading,
    exporting,
    lastError,
    notice,
    fileModel,
    fileLanguage,
    fileMode,
    editDrafts,
    freezeFileSettings,
    getEditDraft,
    setEditDraft,
    hasUnconfirmedDraft,
    getItemText,
    rawTextOf,
    selectedTextOf,
    initEvents,
    disposeEvents,
    initFileDrop,
    disposeFileDrop,
    refreshQueue,
    pickAndEnqueue,
    enqueuePaths,
    handleDroppedPaths,
    cancelItem,
    cancelAll,
    retryItem,
    removeItem,
    clearCompleted,
    exportItem,
    exportItemText
  }
})
