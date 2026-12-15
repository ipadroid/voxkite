<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Copy,
  Loader2,
  Mic,
  Send,
  Sparkles,
  X,
  XCircle
} from 'lucide-vue-next'
import { dictationMessages } from '@/locales/dictation'
import type { DictationSessionSnapshot, DictationState } from '@/types/dictation'

const props = defineProps<{
  snapshot: DictationSessionSnapshot
  retainedText?: string
  visible?: boolean
}>()

const emit = defineEmits<{
  (e: 'cancel'): void
  (e: 'close'): void
  (e: 'copy', text: string): void
  (e: 'open-permissions'): void
}>()

const { locale } = useI18n()
const copied = ref(false)

const msg = computed(() =>
  locale.value.startsWith('en') ? dictationMessages.en.hud : dictationMessages['zh-CN'].hud
)

const isDeliveryBlocked = computed(
  () => props.snapshot.state === 'completed' && props.snapshot.deliveryResult?.status !== 'delivered'
)

const isEmptySpeech = computed(
  () => isDeliveryBlocked.value && !copyableText.value && !props.snapshot.selectedText
)

const stateLabel = computed(() => {
  const st: DictationState = props.snapshot.state || 'idle'
  const en = locale.value.startsWith('en')
  if (st === 'completed' && isDeliveryBlocked.value) {
    const status = props.snapshot.deliveryResult?.status
    if (!status || status === 'unknown') return en ? 'Check whether the text was inserted.' : '请确认文字是否已输入。'
    if (isEmptySpeech.value && !props.snapshot.error && status === 'blocked') {
      return en ? 'No speech detected' : '没听到清楚的语音'
    }
    if (!copyableText.value) return en ? 'Text not inserted' : '没有输入到目标应用'
  }
  if (copyableText.value && (st === 'failed' || isDeliveryBlocked.value)) {
    return en ? 'Text not inserted. You can still copy it.' : '没有输入到目标应用。文字已保留。'
  }
  return msg.value.states[st] || st
})

const deliveredPreviewText = computed(() => {
  if (props.snapshot.state === 'completed' && !isDeliveryBlocked.value && props.snapshot.selectedText) {
    return props.snapshot.selectedText
  }
  return ''
})

const formattedDuration = computed(() => {
  const ms = Math.max(0, props.snapshot.durationMs || 0)
  const sec = (ms / 1000).toFixed(1)
  return `${sec}s`
})

const waveBars = computed(() => {
  // 对真实 RMS 电平做非线性提亮（平方根映射），让日常人声也能清晰驱动波形跳动
  const raw = Math.min(1, Math.max(0, props.snapshot.level || 0))
  const boosted = Math.min(1, Math.max(0.22, Math.sqrt(raw) * 1.15))
  const weights = [0.35, 0.58, 0.82, 0.96, 1.0, 0.92, 0.78, 0.55, 0.34]
  return weights.map(w => Math.max(5, Math.round(boosted * w * 24)))
})

const statusToneClass = computed(() => {
  if (isDeliveryBlocked.value) {
    return 'border-[#A45B10]/30 bg-[var(--warn-light)] text-[var(--warn)]'
  }
  switch (props.snapshot.state) {
    case 'completed':
      return 'border-[#137C54]/30 bg-[#E6F4EE] text-[#137C54]'
    case 'failed':
      return 'border-[#B54242]/30 bg-[var(--danger-light)] text-[var(--danger)]'
    case 'cancelled':
      return 'border-[var(--line)] bg-[var(--bg)] text-[var(--muted)]'
    default:
      return 'border-[#2458D6]/30 bg-[#EEF3FD] text-[#2458D6]'
  }
})

const copyableText = computed(() => {
  if (props.retainedText) return props.retainedText
  if (props.snapshot.deliveryResult?.retainedForCopy && props.snapshot.selectedText) {
    return props.snapshot.selectedText
  }
  return ''
})

const isPermissionIssue = computed(() => {
  const code = (props.snapshot.error?.code || '').toUpperCase()
  const raw = `${props.snapshot.error?.message || ''} ${props.snapshot.deliveryResult?.reason || ''}`
  return (
    code.includes('PERMISSION') ||
    /Accessibility|辅助功能|InputMonitoring|输入监听|Microphone|麦克风|未授权|未授予/i.test(raw)
  )
})

async function handleCopy() {
  const text = copyableText.value
  if (!text) return
  try {
    if (navigator?.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
    }
    copied.value = true
    emit('copy', text)
    window.setTimeout(() => {
      copied.value = false
    }, 1800)
  } catch {
    emit('copy', text)
  }
}
</script>

<template>
  <div
    v-if="visible"
    data-testid="dictation-hud"
    :data-state="snapshot.state"
    class="max-h-[75vh] overflow-y-auto rounded-xl border border-[var(--line)] bg-[var(--paper)] p-4 shadow-lg transition-all"
  >
    <div class="flex items-center justify-between gap-3">
      <div class="flex min-w-0 flex-1 items-center gap-2.5">
        <span
          class="relative inline-flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border"
          :class="statusToneClass"
        >
          <span
            v-if="snapshot.state === 'recording'"
            class="absolute inset-0 rounded-xl bg-[#2458D6]/15 animate-ping"
            aria-hidden="true"
          />
          <Mic v-if="snapshot.state === 'recording'" class="relative h-4 w-4" />
          <Loader2
            v-else-if="snapshot.state === 'preparing' || snapshot.state === 'finalizing'"
            class="h-4 w-4 animate-spin"
          />
          <Sparkles v-else-if="snapshot.state === 'rewriting'" class="h-4 w-4 animate-pulse" />
          <Send v-else-if="snapshot.state === 'delivering'" class="h-4 w-4" />
          <AlertTriangle v-else-if="isDeliveryBlocked" class="h-4 w-4" />
          <CheckCircle2 v-else-if="snapshot.state === 'completed'" class="h-4 w-4" />
          <AlertTriangle v-else-if="snapshot.state === 'failed'" class="h-4 w-4" />
          <XCircle v-else class="h-4 w-4" />
        </span>

        <div class="min-w-0 flex-1">
          <div class="flex items-center gap-2">
            <span class="truncate text-sm font-semibold text-[var(--ink)]">{{ stateLabel }}</span>
            <span class="shrink-0 font-mono text-xs text-[var(--muted)]">{{ formattedDuration }}</span>
          </div>
          <!-- 录音时：居中对称跳动的实时声音波形 -->
          <div
            v-if="snapshot.state === 'recording'"
            class="mt-1.5 flex h-6 items-center gap-[3px]"
            aria-label="Audio level"
          >
            <span
              v-for="(bar, idx) in waveBars"
              :key="idx"
              class="hud-wave-bar w-[3px] rounded-full bg-[#2458D6] transition-all duration-75"
              :style="{ height: bar + 'px' }"
            />
          </div>
        </div>
      </div>

      <div class="flex shrink-0 items-center gap-2">
        <button
          v-if="snapshot.state === 'preparing' || snapshot.state === 'recording' || snapshot.state === 'finalizing' || snapshot.state === 'rewriting'"
          type="button"
          data-testid="hud-cancel-btn"
          class="inline-flex shrink-0 whitespace-nowrap items-center gap-1 rounded-md border border-[var(--line)] px-2.5 py-1 text-xs font-medium text-[var(--ink)] hover:bg-[var(--bg)] cursor-pointer"
          @click="emit('cancel')"
        >
          <X class="h-3.5 w-3.5" />
          {{ msg.cancelBtn }}
        </button>
        <button
          v-else
          type="button"
          data-testid="hud-close-btn"
          class="inline-flex items-center gap-1 rounded-md border border-[var(--line)] px-2.5 py-1 text-xs font-medium text-[var(--muted)] hover:bg-[var(--bg)] cursor-pointer"
          @click="emit('close')"
        >
          {{ msg.closeBtn }}
        </button>
      </div>
    </div>

    <!-- 实时识别预览 / 已上屏文本预览 -->
    <div
      v-if="(snapshot.partialText || deliveredPreviewText) && !copyableText"
      class="mt-3 rounded-lg border border-[var(--line)] bg-[var(--bg)] px-3 py-2 text-xs text-[var(--ink)] break-all"
    >
      {{ deliveredPreviewText || snapshot.partialText }}
    </div>

    <!-- 投递失败或安全拦截：保留文本并提供显式复制按钮 -->
    <div
      v-if="copyableText || snapshot.error"
      class="mt-3 rounded-lg border border-[#B54242]/30 bg-[var(--danger-light)]/60 p-3"
    >
      <p v-if="snapshot.error?.message || snapshot.deliveryResult?.reason" class="text-xs font-medium text-[var(--danger)]">
        {{ snapshot.error?.message || snapshot.deliveryResult?.reason }}
      </p>
      <div
        v-if="isPermissionIssue"
        class="mt-2 flex flex-wrap items-center justify-between gap-2 rounded border border-[#B54242]/25 bg-[var(--paper)] px-2.5 py-2"
      >
        <span class="text-xs text-[var(--muted)]">
          {{ locale.startsWith('en') ? 'Check permissions in Settings → Privacy & Permissions.' : '请在「设置 → 隐私与权限」中检查所需权限。' }}
        </span>
        <button
          type="button"
          data-testid="hud-goto-permissions-btn"
          class="inline-flex shrink-0 items-center gap-1 rounded bg-[#2458D6] px-2.5 py-1 text-xs font-medium text-white hover:bg-[#1E4BB8] cursor-pointer"
          @click="emit('open-permissions')"
        >
          {{ locale.startsWith('en') ? 'Open Permissions' : '前往权限设置' }}
        </button>
      </div>
      <p v-if="copyableText" class="mt-1 text-xs text-[var(--muted)]">
        {{ msg.retainedTip }}
      </p>
      <div v-if="copyableText" class="mt-2 flex items-start justify-between gap-2 rounded border border-[var(--line)] bg-[var(--paper)] p-2">
        <p data-testid="hud-retained-text" class="text-xs text-[var(--ink)] break-all">
          {{ copyableText }}
        </p>
        <button
          type="button"
          data-testid="hud-copy-btn"
          class="inline-flex shrink-0 items-center gap-1 rounded bg-[#2458D6] px-2.5 py-1 text-xs font-medium text-white hover:bg-[#1E4BB8] cursor-pointer"
          @click="handleCopy"
        >
          <Check v-if="copied" class="h-3.5 w-3.5" />
          <Copy v-else class="h-3.5 w-3.5" />
          {{ copied ? msg.copied : msg.copyResult }}
        </button>
      </div>
    </div>
  </div>
</template>
