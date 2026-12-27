<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AlertTriangle,
  Check,
  Copy,
  RefreshCw,
  RotateCcw,
  Sparkles,
  Trash2,
  XCircle
} from 'lucide-vue-next'
import FeatureModelSelect from '@/components/FeatureModelSelect.vue'
import ModeSelector from '@/components/ModeSelector.vue'
import PageHeader from '@/components/PageHeader.vue'
import RewriteModelHint from '@/components/RewriteModelHint.vue'
import StatusIndicator from '@/components/StatusIndicator.vue'
import { formatAsrWarning, isProtectionWarning } from '@/locales/asr'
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
  raw: isEn.value ? 'Raw' : '保留原文',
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
  if (rewriteStore.capabilities.llmStatus === 'missing') {
    return isEn.value ? 'Install a text model to correct or rewrite with AI.' : '安装文本模型后可使用智能纠错和润色'
  }
  if (rewriteStore.capabilities.llmAvailable) {
    const id = rewriteStore.capabilities.llmModelId
    return id
      ? isEn.value
        ? `Local text model ready (${id})`
        : `本地文本模型（${id}）`
      : isEn.value
        ? 'Local text model ready'
        : '本地文本模型已就绪'
  }
  return rewriteStore.capabilities.reason || (isEn.value ? 'Local LLM not ready' : '本地文本模型尚未就绪')
})

const isProtectionFallback = computed(() => {
  const current = rewriteStore.result
  if (!current || !rewriteStore.hasFallback) return false
  const hasProtectionWarning = current.warnings.some(isProtectionWarning)
  const hasProtectionReason = Boolean(current.fallbackReason && isProtectionWarning(current.fallbackReason))
  const hasServiceWarning = current.warnings.some((w) => !isProtectionWarning(w))
  return (hasProtectionWarning || hasProtectionReason) && !hasServiceWarning
})

const formattedFallbackReason = computed(() => {
  const current = rewriteStore.result
  if (!current) return ''
  if (current.fallbackReason) {
    return formatAsrWarning(current.fallbackReason, locale.value)
  }
  if (current.warnings.length > 0) {
    return formatAsrWarning(current.warnings[0], locale.value)
  }
  return isEn.value ? 'Safely fell back' : '原文已保留'
})

const formattedWarnings = computed(() => {
  const current = rewriteStore.result
  if (!current) return []
  const reason = formattedFallbackReason.value
  const seen = new Set<string>()
  const list: string[] = []
  for (const w of current.warnings) {
    const formatted = formatAsrWarning(w, locale.value)
    if (!formatted || formatted === reason || seen.has(formatted)) continue
    seen.add(formatted)
    list.push(formatted)
  }
  return list
})

const resultOutcomeText = computed(() => {
  const current = rewriteStore.result
  if (!current) {
    return ''
  }
  if (rewriteStore.hasFallback) {
    if (current.actualMode === 'raw') return isEn.value ? 'Could not process this text. Original kept.' : '未能完成处理，已保留原文'
    return isEn.value
      ? `Fell back to ${modeLabels.value[current.actualMode]}`
      : `本次改用${modeLabels.value[current.actualMode]}`
  }
  switch (current.actualMode) {
    case 'rewrite':
      return isEn.value ? 'Rewritten' : '已润色'
    case 'smart':
      return isEn.value ? 'Smart-corrected' : '已纠错'
    case 'fast':
      return isEn.value ? 'Corrected' : '已纠错'
    default:
      return isEn.value ? 'Original text' : '保留原文'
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
      :title="isEn ? 'Text Tools' : '文本处理'"
      :subtitle="
        isEn
          ? 'Local correction and rewriting with raw text always preserved.'
          : '在本机纠错或润色。原文不会被覆盖。'
      "
    >
      <template #actions>
        <StatusIndicator v-if="runtimeStore.snapshot.capabilities.text.status !== 'available'" :status="runtimeStore.snapshot.capabilities.text.status" />
      </template>
    </PageHeader>

    <!-- 先选处理模式，风格与保护词仅在需要的模式下出现 -->
    <section class="space-y-3">
      <div class="flex flex-wrap items-start justify-between gap-3">
      <ModeSelector
        :model-value="rewriteStore.mode"
        :llm-available="rewriteStore.capabilities.llmAvailable"
        :llm-status="rewriteStore.capabilities.llmStatus"
        :llm-model-id="rewriteStore.capabilities.llmModelId"
        :disabled="rewriteStore.processing"
        @update:model-value="rewriteStore.setMode"
      />

        <p class="pt-2 text-xs text-[var(--muted)]" data-testid="llm-capability-hint"
          :class="{ 'sr-only': !['smart', 'rewrite'].includes(rewriteStore.mode) && rewriteStore.capabilities.serviceConnected }">
          {{ llmStatusText }}
        </p>
      </div>
      <div
        v-if="rewriteStore.mode === 'smart' || rewriteStore.mode === 'rewrite'"
        data-testid="mode-options-panel"
        class="flex flex-wrap items-center gap-x-4 gap-y-2"
      >
      <FeatureModelSelect v-if="rewriteStore.mode === 'smart' || rewriteStore.mode === 'rewrite'" kind="llmModel" :disabled="rewriteStore.processing" @changed="rewriteStore.refreshCapabilities()" />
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
        <div class="flex min-w-0 flex-[1_1_20rem] flex-wrap items-center gap-2">
          <label for="protected-terms-input" class="text-xs text-[var(--muted)]">
            {{ isEn ? 'Protected terms (comma-separated):' : '保留这些词（用逗号分隔）' }}
          </label>
          <input
          id="protected-terms-input"
          v-model="rewriteStore.protectedTermsInput"
          data-testid="protected-terms-input"
          type="text"
          :placeholder="isEn ? 'e.g. Redis, PostgreSQL, 42' : '例如：Redis, PostgreSQL, 42'"
          class="min-w-0 flex-[1_1_10rem] rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2.5 py-1 text-xs text-[var(--ink)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--accent)]"
          />
        </div>
        <RewriteModelHint class="w-full" />
      </div>
    </section>

    <!-- 原文与处理结果对照视图 -->
    <section class="editors">
      <!-- 原文 -->
      <div class="v-card flex min-w-0 flex-col p-5">
        <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
          <h3 class="text-base font-semibold text-[var(--ink)]">
            {{ isEn ? 'Raw Text' : '原文' }}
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
          :aria-label="isEn ? 'Original' : '原文'"
          v-model="rewriteStore.rawText"
          data-testid="raw-text-input"
          rows="9"
          :placeholder="
            isEn
              ? 'Enter or paste text…'
              : '输入或粘贴想处理的文字…'
          "
          class="w-full flex-1 resize-y rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3 text-sm leading-relaxed text-[var(--ink)] focus:bg-[var(--paper)]"
        />

        <div class="mt-3 flex flex-wrap items-center justify-between gap-2">
          <span class="text-xs text-[var(--muted)]">
            {{ isEn ? 'Original input is never overwritten' : '原文不会被覆盖' }}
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
              {{ isEn ? 'Cancel' : '取消处理' }}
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
                    : '正在处理…'
                  : isEn
                    ? 'Process Text'
                    : '处理文本'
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
              !rewriteStore.hasFallback
                ? 'bg-[var(--accent-light)] text-[var(--accent)]'
                : isProtectionFallback
                  ? 'border border-[var(--line)] bg-[var(--surface)] text-[var(--muted)]'
                  : 'bg-[var(--warn-light)] text-[var(--warn)]'
            "
          >
            {{ resultOutcomeText }}
          </span>
          <details v-if="rewriteStore.result" class="text-xs text-[var(--muted)]">
            <summary>{{ isEn ? 'Details' : '处理详情' }}</summary>
            <div class="flex flex-wrap items-center gap-1.5 pt-1.5">
            <span
              class="rounded-full px-2.5 py-0.5 text-xs font-medium"
              :class="
                !rewriteStore.hasFallback
                  ? 'bg-[var(--accent-light)] text-[var(--accent)]'
                  : isProtectionFallback
                    ? 'border border-[var(--line)] bg-[var(--surface)] text-[var(--muted)]'
                    : 'bg-[var(--warn-light)] text-[var(--warn)]'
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
          </details>
        </div>

        <!-- 降级提示条：保护拦截用低干扰说明，服务故障用告警样式，均不暴露内部英文拒绝串 -->
        <details
          v-if="rewriteStore.hasFallback && rewriteStore.result"
          data-testid="fallback-banner"
          :data-fallback-kind="isProtectionFallback ? 'protection' : 'service'"
          :role="isProtectionFallback ? 'status' : 'alert'"
          open
          class="mb-3 rounded-[var(--radius-control)] border px-3 py-2 text-xs"
          :class="
            isProtectionFallback
              ? 'border-[var(--line)] bg-[var(--surface)] text-[var(--muted)]'
              : 'border-[var(--warn-line)] bg-[var(--warn-light)] text-[var(--warn)]'
          "
        >
          <summary class="flex cursor-pointer items-start gap-2 font-medium focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--warn)]">
            <AlertTriangle v-if="!isProtectionFallback" class="mt-0.5 h-4 w-4 shrink-0" aria-hidden="true" />
            <span>
              {{ resultOutcomeText }}：{{ formattedFallbackReason }}
            </span>
          </summary>
          <p v-if="formattedWarnings.length > 0" class="mt-1 opacity-90" :class="isProtectionFallback ? '' : 'pl-6'">
            {{ formattedWarnings.join('；') }}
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
            {{ isEn ? 'Your result will appear here.' : '处理后的文字会显示在这里。' }}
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
              {{ isEn ? 'View Raw' : '查看原文' }}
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

    <p v-if="['smart', 'rewrite'].includes(rewriteStore.mode)" class="text-xs text-[var(--muted)]">
      {{ isEn ? 'Review any changes. If the model fails, quick correction or the original text is used instead.'
        : '智能处理可能改变措辞，请核对结果。处理失败时会改用快速纠错，或保留原文。' }}
    </p>
  </div>
</template>

<style scoped>
.editors { display:grid; grid-template-columns:repeat(2,minmax(0,1fr)); gap:20px; }
.editors > div { padding:22px; min-height:clamp(19rem,calc(100vh - 285px),42rem); }
.editors > div:last-child { background:linear-gradient(to bottom,color-mix(in srgb,var(--accent-light) 52%,var(--bg)),var(--bg));
  border-color:color-mix(in srgb,var(--accent) 20%,var(--line)); }
.editors :is(textarea,[data-testid=result-output]) {
  background:transparent; border:0; padding:5px 1px; font-size:.94rem; line-height:2; resize:vertical;
}
.editors > div > div:last-of-type { border-top:1px solid var(--line); padding-top:16px; }
.editors [data-testid=clear-input-btn] { border:0; color:var(--muted); box-shadow:none; }
@container (max-width:36rem) { .editors { grid-template-columns:1fr; } }
</style>
