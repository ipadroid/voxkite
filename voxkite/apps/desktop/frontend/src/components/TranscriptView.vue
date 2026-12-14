<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, Copy, Download, FileText } from 'lucide-vue-next'
import { asrMessages } from '@/locales/asr'
import type { ASRSegment } from '@/types/speech'

const props = defineProps<{
  hasResult: boolean
  displayText: string
  rawText: string
  selectedText: string
  segments: ASRSegment[]
  partialSegment: ASRSegment | null
  viewTab: 'selected' | 'raw'
  statusLabel: string
  emptyTitle: string
  emptySubtitle: string
  exportNotice: string
  warnings: string[]
}>()

const emit = defineEmits<{
  (e: 'update:viewTab', tab: 'selected' | 'raw'): void
  (e: 'export-txt'): void
}>()

const { locale } = useI18n()
const msg = computed(() => (locale.value === 'en' ? asrMessages.en : asrMessages['zh-CN']))

const copied = ref(false)
const manualCopyText = ref('')
let copySeq = 0

// 结果文本变化后，迟到的剪贴板 Promise 不得把旧文本手选/成功状态串到新结果
watch(
  () => props.displayText,
  () => {
    copySeq++
    copied.value = false
    manualCopyText.value = ''
  }
)

async function copyText() {
  if (!props.displayText.trim()) return
  const snapshot = props.displayText
  const seq = ++copySeq
  manualCopyText.value = ''
  copied.value = false
  try {
    await navigator.clipboard.writeText(snapshot)
    if (seq !== copySeq || props.displayText !== snapshot) return
    copied.value = true
    setTimeout(() => {
      if (seq === copySeq) copied.value = false
    }, 1800)
  } catch {
    // 剪贴板被拒绝时保留可手选文本，不静默丢失（仅当仍是同一版本结果）
    if (seq !== copySeq || props.displayText !== snapshot) return
    manualCopyText.value = snapshot
  }
}

function formatMs(ms: number): string {
  const totalSec = Math.floor(ms / 1000)
  const mins = Math.floor(totalSec / 60)
  const secs = totalSec % 60
  return `${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`
}

/**
 * 后端回退语义（internal/pipeline/rewrite.go、internal/transcript）：后处理失败/被跳过时
 * 保留原文作为结果，不等于回退快速纠错；格式化时保留原始警告原因。
 */
function formatWarning(raw: string): string {
  if (raw.startsWith('post-processing failed:')) return `${msg.value.warningPostFailed}${raw}`
  if (raw.startsWith('rewrite skipped:')) return `${msg.value.warningRewriteSkipped}${raw}`
  if (raw.startsWith('no text processor is configured')) return `${msg.value.warningNoProcessor}${raw}`
  if (
    raw.startsWith('rewriter failed:') ||
    raw.startsWith('rewriter returned empty text') ||
    raw.startsWith('rewriter output rejected:') ||
    raw.startsWith('normalizer produced empty text')
  ) {
    return `${msg.value.warningRewriterFallback}${raw}`
  }
  return raw
}
</script>

<template>
  <div class="v-card flex h-full flex-col p-5">
    <div class="mb-3 flex items-center justify-between gap-2">
      <h3 class="text-base font-semibold text-[var(--ink)]">识别结果</h3>
      <span class="rounded-full bg-[var(--bg)] px-2.5 py-0.5 text-xs font-medium text-[var(--muted)]">
        {{ statusLabel }}
      </span>
    </div>

    <div class="mb-4 inline-flex w-fit rounded-[var(--radius-control)] bg-[var(--bg)] p-1">
      <button
        type="button"
        class="rounded-[5px] px-3 py-1 text-xs font-medium transition-colors"
        :class="
          viewTab === 'selected'
            ? 'bg-[var(--paper)] text-[var(--accent)] shadow-xs'
            : 'text-[var(--muted)] hover:text-[var(--ink)]'
        "
        @click="emit('update:viewTab', 'selected')"
      >
        整理文本
      </button>
      <button
        type="button"
        class="rounded-[5px] px-3 py-1 text-xs font-medium transition-colors"
        :class="
          viewTab === 'raw'
            ? 'bg-[var(--paper)] text-[var(--accent)] shadow-xs'
            : 'text-[var(--muted)] hover:text-[var(--ink)]'
        "
        @click="emit('update:viewTab', 'raw')"
      >
        原始文本
      </button>
    </div>

    <div class="min-h-[220px] flex-1 overflow-y-auto">
      <div v-if="!hasResult" class="flex h-full flex-col items-center justify-center py-10 text-center">
        <div class="mb-3 flex h-10 w-10 items-center justify-center rounded-lg bg-[var(--accent-light)] text-[var(--accent)]">
          <FileText class="h-5 w-5" />
        </div>
        <p class="text-sm font-medium text-[var(--ink)]">{{ emptyTitle }}</p>
        <p class="mt-1 text-xs text-[var(--muted)]">{{ emptySubtitle }}</p>
      </div>

      <div v-else class="space-y-3 text-sm leading-relaxed">
        <template v-if="viewTab === 'selected'">
          <template v-if="segments.length > 0 && selectedText === rawText">
            <div v-for="seg in segments" :key="`${seg.segmentId}-${seg.revision}`" class="flex gap-3">
              <span
                v-if="seg.startMs !== undefined"
                class="w-11 shrink-0 pt-0.5 text-xs text-[var(--muted)] tabular-nums"
              >
                {{ formatMs(seg.startMs) }}
              </span>
              <p class="text-[var(--ink)]">{{ seg.text }}</p>
            </div>
          </template>
          <p v-else class="whitespace-pre-wrap text-[var(--ink)]">{{ displayText }}</p>

          <p v-if="partialSegment && partialSegment.text" class="text-[var(--muted)] italic">
            {{ partialSegment.text }}
          </p>
        </template>

        <template v-else>
          <p class="whitespace-pre-wrap text-[var(--ink)]">{{ rawText || displayText }}</p>
        </template>

        <div
          v-if="warnings.length > 0"
          class="rounded-[var(--radius-control)] bg-[var(--warn-light)] px-3 py-2 text-xs text-[var(--warn)]"
        >
          {{ warnings.map(formatWarning).join('；') }}
        </div>
      </div>
    </div>

    <div class="mt-4 border-t border-[var(--line)] pt-3">
      <p class="mb-2.5 text-xs text-[var(--muted)]">原始结果保留，最终文本可复制或导出</p>
      <div class="flex flex-wrap items-center gap-2">
        <button
          type="button"
          class="v-btn v-btn-secondary"
          :disabled="!displayText.trim()"
          @click="copyText"
        >
          <Check v-if="copied" class="h-4 w-4 text-[var(--green)]" />
          <Copy v-else class="h-4 w-4" />
          {{ copied ? '已复制' : '复制文本' }}
        </button>

        <button
          type="button"
          class="v-btn v-btn-secondary"
          :disabled="!displayText.trim()"
          @click="emit('export-txt')"
        >
          <Download class="h-4 w-4" />
          导出 TXT
        </button>
      </div>
      <p v-if="exportNotice" class="mt-2 text-xs text-[var(--green)]">{{ exportNotice }}</p>
      <div v-if="manualCopyText" class="mt-3 space-y-2" role="status">
        <p class="text-xs text-[var(--warn)]">{{ msg.realtimeCopyFailed }}</p>
        <label class="sr-only" for="realtime-manual-copy">{{ msg.realtimeManualCopyLabel }}</label>
        <textarea
          id="realtime-manual-copy"
          data-testid="realtime-manual-copy-text"
          :value="manualCopyText"
          readonly
          rows="4"
          class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm text-[var(--ink)]"
          @focus="($event.target as HTMLTextAreaElement).select()"
        />
      </div>
    </div>

    <div class="mt-3 rounded-[var(--radius-control)] border border-[var(--accent-line)] bg-[var(--accent-light)] px-3 py-2 text-xs text-[var(--muted)]">
      音频默认不持久化；仅在服务端返回真实采样偏移时显示时间戳。
    </div>
  </div>
</template>
