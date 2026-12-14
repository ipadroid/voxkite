<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AlertTriangle,
  Check,
  Copy,
  RefreshCw,
  RotateCcw,
  ShieldCheck,
  Sparkles,
  Trash2,
  XCircle
} from 'lucide-vue-next'
import FeatureModelSelect from '@/components/FeatureModelSelect.vue'
import ModeSelector from '@/components/ModeSelector.vue'
import PageHeader from '@/components/PageHeader.vue'
import StatusIndicator from '@/components/StatusIndicator.vue'
import { useRewriteStore } from '@/stores/rewrite'
import { useRuntimeStore } from '@/stores/runtime'
import type { TextMode } from '@/types/rewrite'

const { locale } = useI18n()
const isEn = computed(() => locale.value.startsWith('en'))

const runtimeStore = useRuntimeStore()
const rewriteStore = useRewriteStore()

const copied = ref(false)
const copyError = ref('')

onMounted(() => {
  void rewriteStore.refreshCapabilities()
})

const modeLabels = computed<Record<TextMode, string>>(() => ({
  raw: isEn.value ? 'Raw' : '原始识别',
  fast: isEn.value ? 'Fast' : '快速纠错',
  smart: isEn.value ? 'Smart' : '智能纠错',
  rewrite: isEn.value ? 'Rewrite' : '智能润色'
}))

const styleLabels = computed<Record<string, string>>(() => ({
  '': isEn.value ? 'Natural' : '自然',
  formal: isEn.value ? 'Formal' : '正式',
  concise: isEn.value ? 'Concise' : '简洁',
  casual: isEn.value ? 'Casual' : '日常'
}))

const llmStatusText = computed(() => {
  if (!rewriteStore.capabilities.serviceConnected) {
    return isEn.value ? 'Local AI service disconnected' : '本地 AI 服务未连接'
  }
  if (rewriteStore.capabilities.llmAvailable) {
    const id = rewriteStore.capabilities.llmModelId
    return id
      ? isEn.value
        ? `Local LLM ready (${id})`
        : `本地 LLM 就绪（${id}）`
      : isEn.value
        ? 'Local LLM ready'
        : '本地 LLM 已就绪'
  }
  return rewriteStore.capabilities.reason || (isEn.value ? 'Local LLM not ready' : '本地 LLM 未就绪')
})

const resultOutcomeText = computed(() => {
  const current = rewriteStore.result
  if (!current) {
    return ''
  }
  if (rewriteStore.hasFallback) {
    return isEn.value
      ? `Fell back to ${modeLabels.value[current.actualMode]}`
      : `已回退到${modeLabels.value[current.actualMode]}`
  }
  switch (current.actualMode) {
    case 'rewrite':
      return isEn.value ? 'Rewritten' : '已润色'
    case 'smart':
      return isEn.value ? 'Smart-corrected' : '已智能纠错'
    case 'fast':
      return isEn.value ? 'Corrected' : '已纠错'
    default:
      return isEn.value ? 'Original text' : '原文'
  }
})

let copyGeneration = 0
let copyTimer: number | undefined

function resetCopyFeedback() {
  copyGeneration++
  window.clearTimeout(copyTimer)
  copyError.value = ''
  copied.value = false
}

watch(() => [rewriteStore.resultTaskId, rewriteStore.viewVersion], resetCopyFeedback, { flush: 'sync' })
onUnmounted(resetCopyFeedback)

async function handleCopy() {
  const text = rewriteStore.displayedText
  if (!text || !rewriteStore.result) return
  resetCopyFeedback()
  const generation = copyGeneration
  try {
    if (!navigator.clipboard?.writeText) {
      throw new Error(isEn.value ? 'Clipboard unavailable' : '剪贴板不可用')
    }
    await navigator.clipboard.writeText(text)
    if (generation !== copyGeneration) return
    copied.value = true
    copyTimer = window.setTimeout(resetCopyFeedback, 1800)
  } catch (err) {
    if (generation !== copyGeneration) return
    const message = err instanceof Error ? err.message : String(err)
    copyError.value = isEn.value
      ? `${message} — please retry, or select the result text and copy manually.`
      : `${message}。请重试，或手动选中结果文本复制。`
  }
}
</script>

<template>
  <div class="space-y-4">
    <PageHeader
      :title="isEn ? 'Text Processing' : '文本处理'"
      :subtitle="
        isEn
          ? 'Local correction and rewriting with raw text always preserved.'
          : '在本地完成纠错和润色，始终保留原始文本。'
      "
    >
      <template #actions>
        <StatusIndicator :status="runtimeStore.snapshot.capabilities.text.status" />
      </template>
    </PageHeader>

    <!-- 先选处理模式，风格与保护词仅在需要的模式下出现 -->
    <section class="v-card p-3 space-y-2">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 class="text-base font-semibold text-[var(--ink)]">
            {{ isEn ? 'Processing Mode' : '处理模式' }}
          </h2>
          <p class="text-xs text-[var(--muted)] mt-0.5" data-testid="llm-capability-hint">
            {{ llmStatusText }}
          </p>
        </div>

      </div>

      <FeatureModelSelect v-if="rewriteStore.mode === 'smart' || rewriteStore.mode === 'rewrite'" kind="llmModel" :disabled="rewriteStore.processing" @changed="rewriteStore.refreshCapabilities()" />
      <ModeSelector
        :model-value="rewriteStore.mode"
        :llm-available="rewriteStore.capabilities.llmAvailable"
        :llm-status="rewriteStore.capabilities.llmStatus"
        :llm-model-id="rewriteStore.capabilities.llmModelId"
        :disabled="rewriteStore.processing"
        @update:model-value="rewriteStore.setMode"
      />

      <div
        v-if="rewriteStore.mode === 'smart' || rewriteStore.mode === 'rewrite'"
        data-testid="mode-options-panel"
        class="flex flex-wrap items-center gap-x-4 gap-y-2 border-t border-[var(--line)] pt-3"
      >
        <div v-if="rewriteStore.mode === 'rewrite'" class="flex items-center gap-2">
          <label for="rewrite-style-select" class="text-xs font-medium text-[var(--muted)]">
            {{ isEn ? 'Style' : '润色风格' }}
          </label>
          <select
            id="rewrite-style-select"
            v-model="rewriteStore.style"
            data-testid="rewrite-style-select"
            class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2.5 py-1.5 text-sm text-[var(--ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--accent)]"
          >
            <option v-for="opt in rewriteStore.capabilities.styles" :key="opt.value" :value="opt.value">
              {{ styleLabels[opt.value] ?? opt.label }}
            </option>
          </select>
        </div>
        <div class="flex min-w-0 flex-1 items-center gap-2">
          <label for="protected-terms-input" class="shrink-0 text-xs text-[var(--muted)]">
            {{ isEn ? 'Protected terms (comma-separated):' : '保护词汇（逗号分隔）：' }}
          </label>
          <input
          id="protected-terms-input"
          v-model="rewriteStore.protectedTermsInput"
          data-testid="protected-terms-input"
          type="text"
          :placeholder="isEn ? 'e.g. Redis, PostgreSQL, 42' : '例如：Redis, PostgreSQL, 42'"
          class="min-w-0 flex-1 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2.5 py-1 text-xs text-[var(--ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--accent)]"
          />
        </div>
      </div>
    </section>

    <!-- 原文与处理结果对照视图 -->
    <section class="grid grid-cols-1 gap-3 md:grid-cols-2">
      <!-- 原始文本 -->
      <div class="v-card flex min-w-0 flex-col p-5">
        <div class="mb-3 flex items-center justify-between gap-2">
          <h3 class="text-base font-semibold text-[var(--ink)]">
            {{ isEn ? 'Raw Text' : '原始文本' }}
          </h3>
          <button
            type="button"
            class="v-btn v-btn-secondary !px-2.5 !py-1 !text-xs"
            data-testid="clear-input-btn"
            :disabled="rewriteStore.processing || (!rewriteStore.rawText && !rewriteStore.result)"
            @click="rewriteStore.clearInput"
          >
            <Trash2 class="h-3.5 w-3.5" aria-hidden="true" />
            {{ isEn ? 'Clear' : '清空' }}
          </button>
        </div>

        <textarea
          data-dictation
          v-model="rewriteStore.rawText"
          data-testid="raw-text-input"
          rows="9"
          :placeholder="
            isEn
              ? 'Paste or enter recognized text here...'
              : '在此输入或粘贴需要处理的文本（如语音识别原文）...'
          "
          class="w-full flex-1 resize-y rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3 text-sm leading-relaxed text-[var(--ink)] focus:bg-[var(--paper)]"
        />

        <div class="mt-3 flex flex-wrap items-center justify-between gap-2">
          <span class="text-xs text-[var(--muted)]">
            {{ isEn ? 'Original input is never overwritten' : '原始输入不会被覆盖' }}
          </span>
          <div class="flex items-center gap-2">
            <button
              v-if="rewriteStore.processing"
              type="button"
              class="v-btn v-btn-danger"
              data-testid="cancel-process-btn"
              @click="rewriteStore.cancelProcessing"
            >
              <XCircle class="h-4 w-4" aria-hidden="true" />
              {{ isEn ? 'Cancel' : '取消' }}
            </button>
            <button
              type="button"
              class="v-btn v-btn-primary"
              data-testid="process-text-btn"
              :disabled="rewriteStore.processing || !rewriteStore.rawText.trim()"
              @click="rewriteStore.processText"
            >
              <Sparkles class="h-4 w-4" aria-hidden="true" />
              {{
                rewriteStore.processing
                  ? isEn
                    ? 'Processing...'
                    : '处理中...'
                  : isEn
                    ? 'Process Text'
                    : '开始处理'
              }}
            </button>
          </div>
        </div>
      </div>

      <!-- 处理结果 -->
      <div class="v-card flex min-w-0 flex-col p-5">
        <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
          <h3 class="text-base font-semibold text-[var(--ink)]">
            {{ isEn ? 'Processed Result' : '处理结果' }}
          </h3>
          <span
            v-if="rewriteStore.result"
            data-testid="result-outcome"
            class="rounded-full px-2.5 py-0.5 text-xs font-medium"
            :class="
              rewriteStore.hasFallback
                ? 'bg-[var(--warn-light)] text-[var(--warn)]'
                : 'bg-[var(--accent-light)] text-[var(--accent)]'
            "
          >
            {{ resultOutcomeText }}
          </span>
          <div v-if="rewriteStore.result" class="flex flex-wrap items-center gap-1.5">
            <span
              class="rounded-full px-2.5 py-0.5 text-xs font-medium"
              :class="
                rewriteStore.hasFallback
                  ? 'bg-[var(--warn-light)] text-[var(--warn)]'
                  : 'bg-[var(--accent-light)] text-[var(--accent)]'
              "
              data-testid="actual-mode-badge"
            >
              {{ isEn ? 'Actual:' : '实际模式：' }}
              {{ modeLabels[rewriteStore.result.actualMode] }} ({{ rewriteStore.result.actualMode }})
            </span>
            <span
              class="rounded-full bg-[var(--side)] px-2 py-0.5 text-xs text-[var(--muted)]"
              data-testid="llm-invoked-badge"
            >
              <template v-if="rewriteStore.result.model && !rewriteStore.hasFallback">{{ rewriteStore.result.model }} · </template>
              {{
                rewriteStore.result.llmInvoked
                  ? isEn
                    ? 'LLM invoked'
                    : '已调用本地 LLM'
                  : isEn
                    ? 'Zero LLM'
                    : '未调用 LLM'
              }}
            </span>
          </div>
        </div>

        <!-- 降级提示条：原因可展开 -->
        <details
          v-if="rewriteStore.hasFallback && rewriteStore.result"
          data-testid="fallback-banner"
          role="alert"
          open
          class="mb-3 rounded-[var(--radius-control)] border border-[var(--warn-line)] bg-[var(--warn-light)] px-3 py-2 text-xs text-[var(--warn)]"
        >
          <summary class="flex cursor-pointer items-start gap-2 font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--warn)]">
            <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            <span>
              {{ resultOutcomeText }}：{{
                rewriteStore.result.fallbackReason || (isEn ? 'Safely fell back' : '已安全回退')
              }}
            </span>
          </summary>
          <p v-if="rewriteStore.result.warnings.length > 0" class="mt-1 pl-6 opacity-90">
            {{ rewriteStore.result.warnings.join('；') }}
          </p>
        </details>

        <!-- 错误提示条 -->
        <div
          v-if="rewriteStore.error"
          data-testid="error-banner"
          role="alert"
          class="mb-3 flex items-center justify-between gap-2 rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2 text-xs text-[var(--danger)]"
        >
          <span>{{ rewriteStore.error.message }}</span>
          <button
            v-if="rewriteStore.error.retryable"
            type="button"
            class="v-btn v-btn-secondary !px-2 !py-1 !text-xs"
            data-testid="retry-btn"
            @click="rewriteStore.processText"
          >
            <RefreshCw class="h-3 w-3" aria-hidden="true" />
            {{ isEn ? 'Retry' : '重试' }}
          </button>
        </div>

        <!-- 输出显示区 -->
        <div
          data-testid="result-output"
          class="min-h-[210px] flex-1 whitespace-pre-wrap break-words rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3 text-sm leading-relaxed text-[var(--ink)]"
        >
          <template v-if="rewriteStore.result">
            {{ rewriteStore.displayedText }}
          </template>
          <span v-else class="text-[var(--muted)]">
            {{ isEn ? 'Waiting for processing...' : '等待处理...' }}
          </span>
        </div>

        <div class="mt-3 flex flex-wrap items-center justify-between gap-2">
          <div class="flex items-center gap-2">
            <button
              v-if="rewriteStore.result && rewriteStore.viewVersion === 'selected'"
              type="button"
              class="v-btn v-btn-secondary"
              data-testid="view-raw-btn"
              @click="rewriteStore.showRawVersion"
            >
              <RotateCcw class="h-3.5 w-3.5" aria-hidden="true" />
              {{ isEn ? 'View Raw' : '使用原文' }}
            </button>
            <button
              v-if="rewriteStore.result && rewriteStore.viewVersion === 'raw'"
              type="button"
              class="v-btn v-btn-secondary"
              data-testid="view-processed-btn"
              @click="rewriteStore.showProcessedVersion"
            >
              <Sparkles class="h-3.5 w-3.5" aria-hidden="true" />
              {{ isEn ? 'View Processed' : '查看处理结果' }}
            </button>
          </div>

          <button
            type="button"
            class="v-btn v-btn-secondary"
            data-testid="copy-result-btn"
            :disabled="!rewriteStore.displayedText"
            @click="handleCopy"
          >
            <Check v-if="copied" class="h-3.5 w-3.5 text-[var(--green)]" aria-hidden="true" />
            <Copy v-else class="h-3.5 w-3.5" aria-hidden="true" />
            {{
              copied
                ? isEn
                  ? 'Copied'
                  : '已复制'
                : isEn
                  ? 'Copy Result'
                  : '复制结果'
            }}
          </button>
        </div>
        <p v-if="copyError" class="mt-1 text-xs text-[var(--danger)]">{{ copyError }}</p>
      </div>
    </section>

    <!-- 安全与回退说明 -->
    <section
      class="flex items-start gap-2.5 rounded-[var(--radius-card)] border border-[var(--line)] bg-[var(--paper)] px-4 py-3 text-xs text-[var(--muted)]"
    >
      <ShieldCheck class="mt-0.5 h-4 w-4 shrink-0 text-[var(--green)]" aria-hidden="true" />
      <span>
        {{
          isEn
            ? 'Smart processing may alter wording. Protected terms, numbers, and key semantics are guarded; if local LLM is unavailable, times out, or fails validation, Voxkite safely falls back to Fast or Raw text without cloud retries.'
            : '智能处理可能改变内容。系统会保护专业词汇、数字及关键语义；若本地模型不可用、超时或保护字段校验不通过，将自动安全回退为快速纠错或原始文本，绝不偷偷云端重试。'
        }}
      </span>
    </section>
  </div>
</template>
