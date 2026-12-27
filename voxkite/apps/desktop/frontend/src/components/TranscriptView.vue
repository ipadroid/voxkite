<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, Copy, Download, FileText } from 'lucide-vue-next'
import { asrMessages, formatAsrWarning, isProtectionWarning } from '@/locales/asr'
import { classifyProcessing, classifyRewriteOutcome } from '@/stores/batch'
import type { ASRSegment } from '@/types/speech'

const props = defineProps<{
  hasResult: boolean
  displayText: string
  rawText: string
  selectedText: string
  normalizedText?: string
  rewrittenText?: string
  requestedMode?: string
  actualMode?: string
  completed?: boolean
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

const formatWarning = (raw: string): string => formatAsrWarning(raw, locale.value)
const protectionWarnings = computed(() => props.warnings.filter(isProtectionWarning))
const serviceWarnings = computed(() => props.warnings.filter((w) => !isProtectionWarning(w)))

const rewriteStatusLabel = computed(() => {
  if (!props.completed) return ''
  const status = classifyRewriteOutcome({
    requestedMode: props.requestedMode,
    resultMode: props.actualMode,
    rawText: props.rawText,
    normalizedText: props.normalizedText,
    rewrittenText: props.rewrittenText,
    selectedText: props.selectedText,
    warnings: props.warnings
  })
  if (status === 'corrected') return msg.value.rewriteCorrected
  if (status === 'rewritten') return msg.value.rewriteRewritten
  if (status === 'unchanged') return msg.value.rewriteUnchanged
  if (status === 'adjusted') return msg.value.rewriteAdjusted
  return ''
})

const fallbackStatusLabel = computed(() => {
  if (!props.completed) return ''
  const classification = classifyProcessing({
    requestedMode: props.requestedMode,
    resultMode: props.actualMode,
    warnings: props.warnings
  })
  return classification.outcome === 'fast-fallback' ? msg.value.fallbackToFast : ''
})
</script>

<template>
  <section class="transcript v-card">
    <div class="transcript-header">
      <h3 class="sr-only">{{ locale === 'en' ? 'Transcript' : '转写结果' }}</h3>
      <div class="segmented">
        <button type="button" :aria-pressed="viewTab === 'selected'" @click="emit('update:viewTab', 'selected')">
          {{ msg.selectedTitle }}
        </button>
        <button type="button" :aria-pressed="viewTab === 'raw'" @click="emit('update:viewTab', 'raw')">
          {{ msg.rawTitleNoTs }}
        </button>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <button
          type="button"
          class="v-btn v-btn-secondary"
          :disabled="!displayText.trim()"
          @click="copyText"
        >
          <Check v-if="copied" class="h-4 w-4 text-[var(--green)]" />
          <Copy v-else class="h-4 w-4" />
          {{ copied ? (locale === 'en' ? 'Copied' : '已复制') : (locale === 'en' ? 'Copy text' : '复制文本') }}
        </button>

        <button
          type="button"
          class="v-btn v-btn-secondary"
          :disabled="!displayText.trim()"
          @click="emit('export-txt')"
        >
          <Download class="h-4 w-4" />
          {{ locale === 'en' ? 'Export TXT' : '导出 TXT' }}
        </button>
      </div>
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
        <template v-if="viewTab === 'selected' || segments.length">
          <template v-if="segments.length > 0 && (viewTab === 'raw' || !selectedText || selectedText === rawText)">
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
          v-if="fallbackStatusLabel"
          data-testid="realtime-fallback-status"
          role="status"
          class="rounded-[var(--radius-control)] bg-[var(--warn-light)] px-3 py-2 text-xs text-[var(--warn)]"
        >
          {{ fallbackStatusLabel }}
        </div>

        <div
          v-if="protectionWarnings.length > 0"
          data-testid="realtime-protection-notice"
          role="status"
          class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--surface)] px-3 py-2 text-xs text-[var(--muted)]"
        >
          {{ protectionWarnings.map(formatWarning).join('；') }}
        </div>

        <div
          v-if="serviceWarnings.length > 0"
          data-testid="realtime-service-warning"
          role="status"
          class="rounded-[var(--radius-control)] bg-[var(--warn-light)] px-3 py-2 text-xs text-[var(--warn)]"
        >
          {{ serviceWarnings.map(formatWarning).join('；') }}
        </div>
      </div>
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
    <footer>
      <span>{{ locale === 'en' ? 'Original audio is not saved by default.' : '默认不保留原始录音' }}</span>
      <div class="flex items-center gap-2">
        <span
          v-if="rewriteStatusLabel"
          data-testid="realtime-rewrite-status"
          class="rounded-full bg-[var(--accent-light)] px-2 py-0.5 text-xs font-medium text-[var(--accent)]"
        >
          {{ rewriteStatusLabel }}
        </span>
        <span>{{ statusLabel }}</span>
      </div>
    </footer>
  </section>
</template>
<style scoped>
.transcript { display:flex; flex-direction:column; min-height:clamp(20rem,calc(100vh - 334px),48rem); padding:0 23px; }
.transcript-header,footer { display:flex; gap:12px; align-items:center; justify-content:space-between; flex-wrap:wrap; }
.transcript-header { padding:16px 0; margin-bottom:18px; border-bottom:1px solid var(--line); }
.transcript-header .v-btn { color:var(--muted); background:transparent; padding:3px 6px; border:0; box-shadow:none; }
.transcript-header .v-btn:hover:not(:disabled) { color:var(--accent); }
.transcript p { font-size:.935rem; line-height:2; }
.transcript p.italic { color:var(--accent); font-style:normal; }
footer { margin:18px -23px 0; padding:15px 23px; font-size:var(--text-aux); color:var(--muted);
  border-top:1px solid var(--line); background:var(--surface); border-radius:0 0 var(--radius-card) var(--radius-card); }
</style>
