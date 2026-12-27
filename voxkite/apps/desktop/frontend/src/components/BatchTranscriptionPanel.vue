<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AlertCircle,
  CheckCircle2,
  Copy,
  Download,
  FileAudio,
  Loader2,
  Plus,
  RotateCcw,
  Trash2,
  X
} from 'lucide-vue-next'
import { classifyProcessing, classifyRewriteOutcome, useBatchStore, type FileTextVariant } from '@/stores/batch'
import { useModelsStore } from '@/stores/models'
import { usePreferenceStore } from '@/stores/preferences'
import { useRuntimeStore } from '@/stores/runtime'
import { listOfflineAsrModelOptions, resolveAutoOfflineAsrLabelModel } from '@/stores/speech'
import { useDialogFocus } from '@/composables/useDialogFocus'
import RewriteModelHint from '@/components/RewriteModelHint.vue'
import { asrMessages, formatAsrWarning, isProtectionWarning } from '@/locales/asr'
import type { BatchItemStatus, BatchQueueItem, SpeechMode, SubtitleFormat } from '@/types/speech'

const { locale } = useI18n()
const msg = computed(() => (locale.value === 'en' ? asrMessages.en : asrMessages['zh-CN']))

const prefs = usePreferenceStore()
const batchStore = useBatchStore()
const modelsStore = useModelsStore()
const runtimeStore = useRuntimeStore()

const showSettings = ref(false)
const variants = ['raw', 'selected', 'edited'] as const
const variant = ref<FileTextVariant>('raw')
watch(() => batchStore.selectedItemId, () => { variant.value = 'raw' })
const clearDialogOpen = ref(false)
const pendingClearItemIds = ref<string[]>([])
const pendingRemoveId = ref('')

interface ManualCopyState {
  itemId: string
  text: string
  label: string
}
const manualCopy = ref<ManualCopyState | null>(null)
const copiedState = ref<{ itemId: string; variant: FileTextVariant } | null>(null)
interface CopyAttempt {
  seq: number
  itemId: string
  variant: FileTextVariant
  text: string
}
const activeCopy = ref<CopyAttempt | null>(null)
let copySeq = 0

const clearDialogRef = ref<HTMLElement | null>(null)
useDialogFocus(clearDialogRef, clearDialogOpen, {
  onEscape: () => {
    cancelClearDialog()
  },
  initialFocusSelector: '[data-testid="confirm-clear-cancel"]'
})

onMounted(() => {
  batchStore.initEvents()
  batchStore.initFileDrop()
  void batchStore.refreshQueue()
})

onUnmounted(() => {
  invalidateCopy()
  batchStore.disposeFileDrop()
  batchStore.disposeEvents()
})

// 切换项目后迟到的剪贴板 Promise 不得把手选文本/成功提示串到新项目
watch(
  () => batchStore.selectedItemId,
  (id) => {
    if (activeCopy.value && activeCopy.value.itemId !== id) invalidateCopy()
    if (manualCopy.value && manualCopy.value.itemId !== id) manualCopy.value = null
    if (copiedState.value && copiedState.value.itemId !== id) copiedState.value = null
  }
)

function invalidateCopy(itemId?: string) {
  if (!itemId || activeCopy.value?.itemId === itemId) activeCopy.value = null
  if (manualCopy.value && (!itemId || manualCopy.value.itemId === itemId)) manualCopy.value = null
  if (copiedState.value && (!itemId || copiedState.value.itemId === itemId)) copiedState.value = null
}

const selectedItem = computed<BatchQueueItem | null>(() => {
  return batchStore.queue.items.find((i) => i.id === batchStore.selectedItemId) ?? null
})

const fileModes: Array<{ value: SpeechMode }> = [
  { value: 'raw' },
  { value: 'fast' },
  { value: 'smart' },
  { value: 'rewrite' }
]

function modeLabel(mode: string): string {
  switch (mode) {
    case 'raw':
      return msg.value.modeRaw
    case 'smart':
      return msg.value.modeSmart
    case 'rewrite':
      return msg.value.modeRewrite
    case 'fast':
    default:
      return msg.value.modeFast
  }
}

function classify(item: BatchQueueItem) {
  return classifyProcessing({
    requestedMode: item.mode,
    resultMode: item.result?.mode,
    warnings: item.result?.warnings
  })
}

/** 统一口径：列表行与详情头共用。原文兜底不标快速纠错；仅实际模式确为 fast 才标回退。 */
function actualModeText(item: BatchQueueItem): string {
  const c = classify(item)
  const resultMode = item.result?.mode ?? item.mode
  if (c.outcome === 'raw-fallback') {
    return `${msg.value.actualMode}：${modeLabel(resultMode)}${msg.value.modeNotApplied}`
  }
  if (c.outcome === 'fast-fallback') {
    return `${msg.value.actualMode}：${msg.value.modeFast}（${msg.value.fallbackToFast}）`
  }
  return `${msg.value.actualMode}：${modeLabel(resultMode)}`
}

const selectedClassification = computed(() =>
  selectedItem.value ? classify(selectedItem.value) : classifyProcessing({ requestedMode: '' })
)

const selectedRewriteStatusLabel = computed(() => {
  const item = selectedItem.value
  if (!item || item.status !== 'completed' || !item.result) return ''
  const status = classifyRewriteOutcome({
    requestedMode: item.mode,
    resultMode: item.result.mode,
    rawText: item.result.rawText,
    normalizedText: item.result.normalizedText,
    rewrittenText: item.result.rewrittenText,
    selectedText: item.result.selectedText,
    warnings: item.result.warnings
  })
  if (status === 'corrected') return msg.value.rewriteCorrected
  if (status === 'rewritten') return msg.value.rewriteRewritten
  if (status === 'unchanged') return msg.value.rewriteUnchanged
  if (status === 'adjusted') return msg.value.rewriteAdjusted
  return ''
})

const selectedTitle = computed(() => {
  switch (selectedClassification.value.outcome) {
    case 'raw-fallback':
      return msg.value.selectedFallbackTitle
    case 'fast-fallback':
      return msg.value.selectedFastTitle
    default:
      return msg.value.selectedTitle
  }
})

const modelOptions = computed(() =>
  listOfflineAsrModelOptions({
    catalogModels: modelsStore.models,
    snapshot: runtimeStore.snapshot
  })
)

const autoModelLabel = computed(() =>
  resolveAutoOfflineAsrLabelModel({
    preferredModel: prefs.preferences.audio.asrModel,
    catalogModels: modelsStore.models,
    snapshot: runtimeStore.snapshot
  })
)

function statusBadge(status: BatchItemStatus): string {
  switch (status) {
    case 'decoding':
      return msg.value.statusDecoding
    case 'transcribing':
      return msg.value.statusTranscribing
    case 'completed':
      return msg.value.statusCompleted
    case 'failed':
      return msg.value.statusFailed
    case 'canceled':
      return msg.value.statusCanceled
    default:
      return msg.value.statusPending
  }
}

function statusBadgeCls(status: BatchItemStatus): string {
  switch (status) {
    case 'decoding':
    case 'transcribing':
      return 'bg-[var(--accent-light)] text-[var(--accent)]'
    case 'completed':
      return 'bg-[var(--green-light)] text-[var(--green)]'
    case 'failed':
      return 'bg-[var(--danger-light)] text-[var(--danger)]'
    case 'canceled':
      return 'bg-[var(--bg)] text-[var(--muted)]'
    default:
      return 'bg-[var(--bg)] text-[var(--muted)]'
  }
}

function formatSize(bytes: number): string {
  if (!bytes) return '0 B'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

function formatMs(ms: number): string {
  const totalSec = Math.floor(ms / 1000)
  const mins = Math.floor(totalSec / 60)
  const secs = totalSec % 60
  const hours = Math.floor(mins / 60)
  const mm = hours > 0 ? String(mins % 60).padStart(2, '0') : String(mins).padStart(2, '0')
  return hours > 0 ? `${hours}:${mm}:${String(secs).padStart(2, '0')}` : `${mm}:${String(secs).padStart(2, '0')}`
}

const formatWarning = (raw: string): string => formatAsrWarning(raw, locale.value)

const displayWarnings = computed<string[]>(() => selectedItem.value?.result?.warnings ?? [])
const isPureProtectionWarning = computed(
  () => displayWarnings.value.length > 0 && displayWarnings.value.every(isProtectionWarning)
)

function handleExport(item: BatchQueueItem, fmt: SubtitleFormat) {
  void batchStore.exportItem(item, fmt)
}

function handleExportText(item: BatchQueueItem, variant: FileTextVariant) {
  void batchStore.exportItemText(item, variant)
}

function isCurrentCopy(attempt: CopyAttempt): boolean {
  if (activeCopy.value?.seq !== attempt.seq) return false
  if (batchStore.selectedItemId !== attempt.itemId) return false
  const item = batchStore.queue.items.find((i) => i.id === attempt.itemId)
  if (!item) return false
  if (attempt.variant === 'edited' && batchStore.getEditDraft(item) !== attempt.text) return false
  return true
}

async function copyVariant(item: BatchQueueItem, variant: FileTextVariant) {
  const text = batchStore.getItemText(item, variant)
  if (!text.trim()) return
  const attempt: CopyAttempt = { seq: ++copySeq, itemId: item.id, variant, text }
  activeCopy.value = attempt
  manualCopy.value = null
  copiedState.value = null
  try {
    await navigator.clipboard.writeText(text)
    if (!isCurrentCopy(attempt)) return
    copiedState.value = { itemId: item.id, variant }
    batchStore.notice =
      variant === 'raw' ? msg.value.copiedRaw : variant === 'edited' ? msg.value.copiedEdited : msg.value.copiedSelected
    const seq = attempt.seq
    setTimeout(() => {
      if (activeCopy.value?.seq === seq && copiedState.value?.itemId === item.id && copiedState.value?.variant === variant) {
        copiedState.value = null
        activeCopy.value = null
      }
    }, 1800)
  } catch {
    if (!isCurrentCopy(attempt)) return
    manualCopy.value = {
      itemId: item.id,
      text,
      label: variant === 'raw' ? msg.value.copyRaw : variant === 'edited' ? msg.value.copyEdited : msg.value.copySelected
    }
  }
}

function isCopied(itemId: string, variant: FileTextVariant): boolean {
  return copiedState.value?.itemId === itemId && copiedState.value?.variant === variant
}

const manualCopyForSelected = computed(() =>
  manualCopy.value && manualCopy.value.itemId === selectedItem.value?.id ? manualCopy.value : null
)

function onEditDraftInput(itemId: string, event: Event) {
  const target = event.target as HTMLTextAreaElement
  batchStore.setEditDraft(itemId, target.value)
  // 编辑新版本后，旧版本的迟到复制结果/手选文本作废
  if (activeCopy.value?.itemId === itemId && activeCopy.value?.variant === 'edited') invalidateCopy(itemId)
  if (manualCopy.value?.itemId === itemId) manualCopy.value = null
  if (copiedState.value?.itemId === itemId && copiedState.value?.variant === 'edited') copiedState.value = null
}

const endedItems = computed(() =>
  batchStore.queue.items.filter((i) => i.status === 'completed' || i.status === 'failed' || i.status === 'canceled')
)

function requestClearCompleted() {
  invalidateCopy()
  const withDrafts = endedItems.value.filter((i) => batchStore.hasUnconfirmedDraft(i))
  if (withDrafts.length === 0) {
    void batchStore.clearCompleted()
    return
  }
  pendingClearItemIds.value = withDrafts.map((i) => i.fileName)
  pendingRemoveId.value = ''
  clearDialogOpen.value = true
}

function requestRemove(item: BatchQueueItem) {
  invalidateCopy(item.id)
  if (batchStore.hasUnconfirmedDraft(item)) {
    pendingClearItemIds.value = [item.fileName]
    pendingRemoveId.value = item.id
    clearDialogOpen.value = true
    return
  }
  void batchStore.removeItem(item.id)
}

async function confirmDialogAction() {
  clearDialogOpen.value = false
  if (pendingRemoveId.value) {
    const id = pendingRemoveId.value
    pendingRemoveId.value = ''
    await batchStore.removeItem(id)
  } else {
    await batchStore.clearCompleted()
  }
}

function cancelClearDialog() {
  clearDialogOpen.value = false
  pendingRemoveId.value = ''
  pendingClearItemIds.value = []
}
</script>

<template>
  <div class="space-y-4">
    <div
      v-if="batchStore.lastError"
      data-testid="batch-error-banner"
      class="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-card)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-4 py-3 text-xs text-[var(--danger)]"
    >
      <div class="flex min-w-0 items-center gap-2">
        <AlertCircle class="h-4 w-4 shrink-0" />
        <span class="break-words">
          <strong>[{{ batchStore.lastError.code }}]</strong>
          {{ batchStore.lastError.message }}
        </span>
      </div>
      <button type="button" class="shrink-0 text-xs underline" @click="batchStore.lastError = null">
        {{ msg.close }}
      </button>
    </div>

    <div
      v-if="batchStore.notice"
      data-testid="batch-notice-banner"
      class="flex flex-wrap items-center gap-2 rounded-[var(--radius-card)] border border-[var(--green-line)] bg-[var(--green-light)] px-4 py-2.5 text-xs text-[var(--green)]"
    >
      <CheckCircle2 class="h-4 w-4 shrink-0" />
      <span class="break-words">{{ batchStore.notice }}</span>
    </div>

    <div class="batch-control">
            <button
              type="button"
              data-testid="btn-batch-add"
              class="v-btn v-btn-primary whitespace-normal !py-1.5 !px-3 !text-xs"
              @click="batchStore.pickAndEnqueue()"
            >
              <Plus class="h-3.5 w-3.5 shrink-0" />
              {{ msg.addFiles }}
            </button>
      <span class="text-xs text-[var(--muted)]">{{ msg.queueHint }}</span>
      <button class="ml-auto text-sm text-[var(--muted)]" type="button" data-testid="file-settings-toggle"
        :aria-expanded="showSettings" aria-controls="file-settings" @click="showSettings = !showSettings">
        {{ msg.fileSettings }} {{ showSettings ? '⌃' : '⌄' }}
      </button>
    </div>
    <section v-show="showSettings" id="file-settings" class="v-card space-y-3 p-4" :aria-label="msg.fileSettings">
      <p class="text-xs text-[var(--muted)]">{{ msg.fileSettingsHint }}</p>
      <div class="grid grid-cols-1 gap-3 sm:grid-cols-3">
        <div class="min-w-0">
          <label for="file-model-select" class="mb-1.5 block text-xs font-medium text-[var(--muted)]">{{ msg.model }}</label>
          <select
            id="file-model-select"
            v-model="batchStore.fileModel"
            data-testid="file-model"
            class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm text-[var(--ink)]"
          >
            <option value="">{{ msg.modelAuto }}{{ autoModelLabel ? ' · ' + autoModelLabel : '' }}</option>
            <option v-for="id in modelOptions" :key="id" :value="id">{{ id }}</option>
          </select>
        </div>
        <div class="min-w-0">
          <label for="file-language-select" class="mb-1.5 block text-xs font-medium text-[var(--muted)]">{{ msg.language }}</label>
          <select
            id="file-language-select"
            v-model="batchStore.fileLanguage"
            data-testid="file-language"
            class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm text-[var(--ink)]"
          >
            <option value="">{{ msg.languageAuto }}</option>
            <option value="zh">{{ msg.languageZh }}</option>
            <option value="en">{{ msg.languageEn }}</option>
          </select>
        </div>
        <div class="min-w-0">
          <span class="mb-1.5 block text-xs font-medium text-[var(--muted)]">{{ msg.mode }}</span>
          <div class="flex flex-wrap gap-2" role="group" :aria-label="msg.mode">
            <button
              v-for="item in fileModes"
              :key="item.value"
              type="button"
              :data-testid="`file-mode-${item.value}`"
              :aria-pressed="batchStore.fileMode === item.value"
              class="whitespace-normal rounded-[var(--radius-control)] border px-3 py-1.5 text-xs font-medium leading-snug transition-colors"
              :class="
                batchStore.fileMode === item.value
                  ? 'border-[var(--accent)] bg-[var(--accent-light)] text-[var(--accent)]'
                  : 'border-[var(--line)] bg-[var(--paper)] text-[var(--ink)] hover:bg-[var(--bg)]'
              "
              @click="batchStore.fileMode = item.value"
            >
              {{ modeLabel(item.value) }}
            </button>
          </div>
          <RewriteModelHint
            v-if="batchStore.fileMode === 'smart' || batchStore.fileMode === 'rewrite'"
            class="mt-1.5"
          />
        </div>
      </div>
      <p class="text-xs leading-relaxed text-[var(--muted)]">{{ msg.supportedFormats }} {{ msg.dropHint }}</p>
    </section>

    <div class="batch-layout">
      <!-- 左侧：统一队列（选文件与拖放共用） -->
      <div
        class="v-card min-w-0 space-y-4 overflow-hidden p-5"
        data-file-drop-target="batch-asr"
        data-testid="batch-drop-zone"
      >
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="min-w-0">
            <h3 class="text-base font-semibold text-[var(--ink)]">{{ msg.queueTitle }} · {{ batchStore.queue.totalCount }}</h3>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <button
              v-if="batchStore.queue.running"
              type="button"
              data-testid="btn-batch-cancel-all"
              class="v-btn v-btn-secondary whitespace-normal !py-1.5 !px-3 !text-xs"
              @click="invalidateCopy(); batchStore.cancelAll()"
            >
              <X class="h-3.5 w-3.5 shrink-0" />
              {{ msg.cancelAll }}
            </button>
            <button
              v-if="batchStore.queue.completedCount + batchStore.queue.failedCount + batchStore.queue.canceledCount > 0"
              type="button"
              data-testid="btn-batch-clear"
              class="v-btn v-btn-secondary whitespace-normal !py-1.5 !px-3 !text-xs"
              @click="requestClearCompleted"
            >
              {{ msg.clearFinished }}
            </button>
          </div>
        </div>

        <div class="sr-only">
          <span>{{ msg.total }} {{ batchStore.queue.totalCount }}</span>
          <span>{{ msg.pending }} {{ batchStore.queue.pendingCount }}</span>
          <span>{{ msg.running }} {{ batchStore.queue.activeCount }}</span>
          <span class="text-[var(--green)]">{{ msg.completed }} {{ batchStore.queue.completedCount }}</span>
          <span v-if="batchStore.queue.failedCount > 0" class="text-[var(--danger)]">
            {{ msg.failed }} {{ batchStore.queue.failedCount }}
          </span>
        </div>

        <div
          v-if="batchStore.queue.items.length === 0"
          data-testid="batch-empty-state"
          class="flex flex-col items-center justify-center rounded-[var(--radius-control)] border border-dashed border-[var(--line)] px-6 py-10 text-center"
        >
          <FileAudio class="mb-2 h-7 w-7 text-[var(--accent)]" />
          <p class="text-sm font-medium text-[var(--ink)]">{{ msg.emptyTitle }}</p>
          <p class="mt-1 text-xs leading-relaxed text-[var(--muted)]">{{ msg.emptyHint }}</p>
        </div>

        <div v-else class="space-y-2.5" data-testid="batch-queue-list">
          <div
            v-for="item in batchStore.queue.items"
            :key="item.id"
            class="rounded-[var(--radius-control)] border p-3 transition-colors"
            :class="
              batchStore.selectedItemId === item.id
                ? 'border-[var(--accent)] bg-[var(--accent-light)]/40'
                : 'border-[var(--line)] bg-[var(--paper)]'
            "
            :data-testid="`batch-item-${item.id}`"
          >
            <div class="flex min-w-0 flex-wrap items-start justify-between gap-2">
              <button
                type="button"
                class="min-w-0 flex-1 cursor-pointer overflow-hidden text-left"
                :aria-label="`${item.fileName}，${statusBadge(item.status)}`"
                @click="batchStore.selectedItemId = item.id"
              >
                <div class="flex min-w-0 flex-wrap items-center gap-2">
                  <span class="min-w-0 flex-1 truncate text-sm font-medium text-[var(--ink)]" :title="item.fileName">
                    {{ item.fileName }}
                  </span>
                  <span class="whitespace-normal rounded-full px-2 py-0.5 text-xs font-medium" :class="statusBadgeCls(item.status)">
                    {{ statusBadge(item.status) }}
                  </span>
                </div>
                <div class="mt-1 text-xs leading-relaxed text-[var(--muted)]">
                  {{ formatSize(item.fileSize) }} · {{ msg.requestedMode }} {{ modeLabel(item.mode) }}
                  <span v-if="item.result"> · {{ actualModeText(item) }}</span> · {{ item.language === 'zh' ? msg.languageZh : item.language === 'en' ? msg.languageEn : msg.languageAuto }} · {{ item.model || msg.modelAuto }}
                  <span v-if="item.decoded"> · {{ msg.decodedBadge }}</span>
                </div>
              </button>

              <div class="flex shrink-0 flex-wrap items-center gap-1.5">
                <button
                  v-if="item.status === 'pending' || item.status === 'decoding' || item.status === 'transcribing'"
                  type="button"
                  :data-testid="`btn-cancel-item-${item.id}`"
                  class="v-btn v-btn-secondary whitespace-normal !py-1 !px-2 !text-xs"
                  @click="invalidateCopy(item.id); batchStore.cancelItem(item.id)"
                >
                  <X class="h-3 w-3 shrink-0" />
                  {{ msg.cancel }}
                </button>
                <button
                  v-if="item.status === 'failed' || item.status === 'canceled'"
                  type="button"
                  :data-testid="`btn-retry-item-${item.id}`"
                  class="v-btn v-btn-secondary whitespace-normal !py-1 !px-2 !text-xs"
                  @click="batchStore.retryItem(item.id)"
                >
                  <RotateCcw class="h-3 w-3 shrink-0" />
                  {{ msg.retry }}
                </button>
                <button
                  v-if="item.status === 'completed' || item.status === 'failed' || item.status === 'canceled'"
                  type="button"
                  :data-testid="`btn-remove-item-${item.id}`"
                  :aria-label="`${msg.removeItem} ${item.fileName}`"
                  class="v-btn v-btn-secondary whitespace-normal !py-1 !px-2 !text-xs"
                  @click="requestRemove(item)"
                >
                  <Trash2 class="h-3 w-3 shrink-0" />
                  <span class="sr-only">{{ msg.remove }}</span>
                </button>
              </div>
            </div>

            <div v-if="item.status === 'decoding' || item.status === 'transcribing'" class="mt-2 flex items-center gap-2">
              <Loader2 class="h-3.5 w-3.5 animate-spin text-[var(--accent)]" />
              <div class="h-1.5 flex-1 overflow-hidden rounded-full bg-[var(--side)]">
                <div class="h-full rounded-full bg-[var(--accent)] transition-all duration-150" :style="{ width: `${item.progress}%` }" />
              </div>
              <span class="text-xs tabular-nums text-[var(--muted)]">{{ item.progress }}%</span>
            </div>

            <p v-if="item.error" class="mt-2 break-words text-xs text-[var(--danger)]">
              [{{ item.error.code }}] {{ item.error.message }}
            </p>
          </div>
        </div>
      </div>
        <p v-if="batchStore.queue.items.length" class="drop-hint">{{ msg.dropHint }}</p>

      <!-- 右侧：原文 / 整理稿 / 编辑副本 + 字幕导出 -->
      <div class="v-card flex min-w-0 flex-col gap-4 overflow-hidden p-5">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <div class="segmented" v-if="selectedItem?.status === 'completed' && selectedItem.result">
            <button v-for="view in variants" :key="view" type="button"
              :data-testid="'show-' + view" :aria-pressed="variant === view" @click="variant = view">
              {{ view === 'raw' ? msg.rawTitleNoTs : view === 'selected' ? msg.selectedTitle : msg.editedTitle }}
            </button>
          </div>
          <h3 v-else class="text-base font-semibold">{{ msg.detailTitle }}</h3>
          <span
            v-if="selectedItem?.status === 'completed'"
            class="whitespace-normal rounded-full px-2.5 py-0.5 text-xs font-medium"
            :class="selectedItem.hasRealTimestamps ? 'bg-[var(--green-light)] text-[var(--green)]' : 'bg-[var(--warn-light)] text-[var(--warn)]'"
          >
            {{ selectedItem.hasRealTimestamps ? msg.hasTimestamps : msg.noTimestamps }}
          </span>
        </div>

        <div
          v-if="!selectedItem || selectedItem.status !== 'completed' || !selectedItem.result"
          class="flex flex-1 flex-col items-center justify-center rounded-[var(--radius-control)] border border-dashed border-[var(--line)] p-6 text-center text-xs leading-relaxed text-[var(--muted)]"
        >
          {{ msg.selectCompletedHint }}
        </div>

        <template v-else>
          <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs leading-relaxed text-[var(--muted)]">
            <span>{{ msg.requestedMode }}：{{ modeLabel(selectedItem.mode) }}</span>
            <span>{{ actualModeText(selectedItem) }}</span>
            <span
              v-if="selectedRewriteStatusLabel"
              :data-testid="`batch-rewrite-status-${selectedItem.id}`"
              class="rounded-full bg-[var(--accent-light)] px-2 py-0.5 font-medium text-[var(--accent)]"
            >
              {{ selectedRewriteStatusLabel }}
            </span>
            <span>{{ selectedItem.model || msg.modelAuto }}</span>
          </div>

          <div
            v-if="displayWarnings.length > 0"
            :data-testid="`item-warnings-${selectedItem.id}`"
            :data-warning-kind="isPureProtectionWarning ? 'protection' : 'service'"
            class="rounded-[var(--radius-control)] border px-3 py-2 text-xs leading-relaxed"
            :class="
              isPureProtectionWarning
                ? 'border-[var(--line)] bg-[var(--surface)] text-[var(--muted)]'
                : 'border-[var(--warn-line)] bg-[var(--warn-light)] text-[var(--warn)]'
            "
            role="status"
          >
            {{ displayWarnings.map(formatWarning).join('；') }}
          </div>

          <section v-show="variant === 'raw'" :aria-label="selectedItem.hasRealTimestamps ? msg.rawTitle : msg.rawTitleNoTs">
            <h4 class="sr-only">
              {{ selectedItem.hasRealTimestamps ? msg.rawTitle : msg.rawTitleNoTs }}
            </h4>
            <div class="max-h-[180px] space-y-2 overflow-y-auto rounded-[var(--radius-control)] bg-[var(--bg)] p-3 text-sm text-[var(--ink)]">
              <template v-if="selectedItem.result.segments.length > 0">
                <div v-for="seg in selectedItem.result.segments" :key="`${seg.segmentId}-${seg.revision}`" class="flex gap-3">
                  <span v-if="selectedItem.hasRealTimestamps && seg.startMs !== undefined" class="w-11 shrink-0 pt-0.5 text-xs text-[var(--muted)] tabular-nums">
                    {{ formatMs(seg.startMs) }}
                  </span>
                  <p class="whitespace-pre-wrap leading-relaxed">{{ seg.text }}</p>
                </div>
              </template>
              <p v-else class="whitespace-pre-wrap leading-relaxed">{{ batchStore.rawTextOf(selectedItem) }}</p>
            </div>
          </section>

          <section v-show="variant === 'selected'" :aria-label="selectedTitle">
            <h4 class="sr-only">{{ selectedTitle }}</h4>
            <div class="max-h-[140px] overflow-y-auto rounded-[var(--radius-control)] bg-[var(--bg)] p-3 text-sm text-[var(--ink)]">
              <p class="whitespace-pre-wrap leading-relaxed">{{ batchStore.selectedTextOf(selectedItem) }}</p>
            </div>
          </section>

          <section v-show="variant === 'edited'" :aria-label="msg.editedTitle">
            <label :for="`edit-draft-${selectedItem.id}`" class="mb-1.5 block text-xs font-semibold text-[var(--ink)]">
              {{ locale === 'en' ? 'Edits stay in this session and do not change the original or subtitles.' : '改动只保存在当前会话，不影响原文或字幕。' }}
            </label>
            <textarea
              :id="`edit-draft-${selectedItem.id}`"
              :data-testid="`edit-draft-${selectedItem.id}`"
              :value="batchStore.getEditDraft(selectedItem)"
              rows="9"
              class="w-full resize-y rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm text-[var(--ink)]"
              @input="onEditDraftInput(selectedItem.id, $event)"
            />
          </section>

          <div v-if="manualCopyForSelected" class="space-y-2 rounded-[var(--radius-control)] border border-[var(--warn-line)] bg-[var(--warn-light)] p-3" role="status">
            <p class="text-xs leading-relaxed text-[var(--warn)]">{{ msg.manualCopyHint }}</p>
            <label class="sr-only" for="manual-copy-textarea">{{ msg.manualCopyLabel }}</label>
            <textarea
              id="manual-copy-textarea"
              data-testid="manual-copy-text"
              :value="manualCopyForSelected.text"
              readonly
              rows="4"
              class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm text-[var(--ink)]"
              @focus="($event.target as HTMLTextAreaElement).select()"
            />
            <p v-if="manualCopyForSelected.label" class="text-xs text-[var(--muted)]">{{ manualCopyForSelected.label }}</p>
          </div>

          <div
            v-if="!selectedItem.hasRealTimestamps"
            data-testid="no-timestamps-hint"
            class="rounded-[var(--radius-control)] border border-[var(--warn-line)] bg-[var(--warn-light)] px-3 py-2 text-xs leading-relaxed text-[var(--warn)]"
          >
            {{ msg.noTimestampsHint }}
          </div>

          <div class="batch-actions">
            <button v-show="variant === 'raw'" type="button" data-testid="btn-copy-raw" class="v-btn v-btn-secondary whitespace-normal !text-xs" @click="copyVariant(selectedItem, 'raw')">
              <Copy class="h-3.5 w-3.5 shrink-0" />
              {{ isCopied(selectedItem.id, 'raw') ? msg.copiedRaw : msg.copyRaw }}
            </button>
            <button v-show="variant === 'selected'" type="button" data-testid="btn-copy-selected" class="v-btn v-btn-secondary whitespace-normal !text-xs" @click="copyVariant(selectedItem, 'selected')">
              <Copy class="h-3.5 w-3.5 shrink-0" />
              {{ isCopied(selectedItem.id, 'selected') ? msg.copiedSelected : msg.copySelected }}
            </button>
            <button v-show="variant === 'edited'" type="button" data-testid="btn-copy-edited" class="v-btn v-btn-secondary whitespace-normal !text-xs" @click="copyVariant(selectedItem, 'edited')">
              <Copy class="h-3.5 w-3.5 shrink-0" />
              {{ isCopied(selectedItem.id, 'edited') ? msg.copiedEdited : msg.copyEdited }}
            </button>
            <button v-show="variant === 'raw'" type="button" data-testid="btn-export-raw" class="v-btn v-btn-secondary whitespace-normal !text-xs" :disabled="batchStore.exporting" @click="handleExportText(selectedItem, 'raw')">
              <Download class="h-3.5 w-3.5 shrink-0" />
              {{ msg.exportRaw }}
            </button>
            <button v-show="variant === 'selected'"
              type="button"
              data-testid="btn-export-txt"
              class="v-btn v-btn-secondary whitespace-normal !text-xs"
              :disabled="batchStore.exporting"
              @click="handleExportText(selectedItem, 'selected')"
            >
              <Download class="h-3.5 w-3.5 shrink-0" />
              {{ msg.exportSelected }}
            </button>
            <button v-show="variant === 'edited'" type="button" data-testid="btn-export-edited" class="v-btn v-btn-secondary whitespace-normal !text-xs" :disabled="batchStore.exporting" @click="handleExportText(selectedItem, 'edited')">
              <Download class="h-3.5 w-3.5 shrink-0" />
              {{ msg.exportEdited }}
            </button>
            <button
              type="button"
              data-testid="btn-export-srt"
              class="v-btn v-btn-primary whitespace-normal !text-xs"
              :disabled="batchStore.exporting || !selectedItem.hasRealTimestamps"
              @click="handleExport(selectedItem, 'srt')"
            >
              <Download class="h-3.5 w-3.5 shrink-0" />
              {{ msg.exportSrt }}
            </button>
            <button
              type="button"
              data-testid="btn-export-vtt"
              class="v-btn v-btn-primary whitespace-normal !text-xs"
              :disabled="batchStore.exporting || !selectedItem.hasRealTimestamps"
              @click="handleExport(selectedItem, 'vtt')"
            >
              <Download class="h-3.5 w-3.5 shrink-0" />
              {{ msg.exportVtt }}
            </button>
          </div>
          <p class="text-xs leading-relaxed text-[var(--muted)]">{{ msg.subtitleNote }}</p>
        </template>
      </div>
    </div>

    <!-- 清除/移除未确认编辑稿的危险确认（useDialogFocus：Esc 关闭并回焦点，默认聚焦取消） -->
    <div
      v-if="clearDialogOpen"
      ref="clearDialogRef"
      data-testid="confirm-clear-dialog"
      role="dialog"
      aria-modal="true"
      :aria-label="msg.clearConfirmTitle"
      class="fixed inset-0 z-50 flex items-center justify-center bg-black/40 p-4"
    >
      <div class="w-full max-w-md rounded-[var(--radius-card)] bg-[var(--paper)] p-5 shadow-lg">
        <h3 class="text-base font-semibold text-[var(--ink)]">{{ msg.clearConfirmTitle }}</h3>
        <p class="mt-2 text-sm leading-relaxed text-[var(--muted)]">{{ msg.clearConfirmBody }}</p>
        <ul class="mt-2 list-disc pl-5 text-xs text-[var(--muted)]">
          <li v-for="name in pendingClearItemIds" :key="name">{{ name }}</li>
        </ul>
        <div class="mt-4 flex flex-wrap justify-end gap-2">
          <button
            type="button"
            data-testid="confirm-clear-cancel"
            class="v-btn v-btn-secondary whitespace-normal"
            @click="cancelClearDialog"
          >
            {{ locale === 'en' ? 'Keep files' : '先不清除' }}
          </button>
          <button
            type="button"
            data-testid="confirm-clear-ok"
            class="v-btn v-btn-secondary whitespace-normal !border-[var(--danger-line)] !bg-[var(--danger-light)] !text-[var(--danger)]"
            @click="confirmDialogAction"
          >
            {{ msg.clearConfirmOk }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.batch-control,.batch-actions { display:flex; align-items:center; flex-wrap:wrap; gap:12px; }
.batch-layout { display:grid; gap:18px; grid-template-columns:minmax(15rem,34%) minmax(0,1fr); }
.batch-layout > div { padding:18px; min-height:clamp(18rem,calc(100vh - 258px),42rem); }
.batch-layout > div:first-child { display:flex; flex-direction:column; }
.batch-layout [data-testid=batch-empty-state] { flex:1; }
.drop-hint { font-size:var(--text-aux); color:var(--muted); text-align:center; padding:18px; background:var(--surface);
  margin-top:auto; border:1px dashed var(--line-strong); border-radius:11px; }
.batch-layout section > div { max-height:clamp(12rem,36vh,28rem); padding:5px 0; font-size:.94rem; }
.batch-layout section p { line-height:1.9; }
.batch-actions { margin-top:auto; border-top:1px solid var(--line); padding-top:15px; gap:8px; }
.batch-actions > button { padding:5px 10px; }
.batch-layout > div:last-child > div:first-child { padding-bottom:14px; border-bottom:1px solid var(--line); }
@container (max-width:37rem) { .batch-layout { grid-template-columns:minmax(0,1fr); } .batch-layout > div { min-height:auto; } }
</style>
