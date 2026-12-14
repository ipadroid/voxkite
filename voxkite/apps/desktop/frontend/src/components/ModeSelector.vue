<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Sparkles, Zap, FileText, Wand2 } from 'lucide-vue-next'
import type { TextMode } from '@/types/rewrite'
import type { CapabilityStatus } from '@/types/runtime'

const props = withDefaults(
  defineProps<{
    modelValue: TextMode
    llmAvailable?: boolean
    llmStatus?: CapabilityStatus
    llmModelId?: string
    disabled?: boolean
    compact?: boolean
  }>(),
  {
    llmAvailable: false,
    llmStatus: 'unknown',
    llmModelId: '',
    disabled: false,
    compact: false
  }
)

const emit = defineEmits<{
  (e: 'update:modelValue', value: TextMode): void
}>()

const { locale } = useI18n()
const isEn = computed(() => locale.value.startsWith('en'))
const rootRef = ref<HTMLElement | null>(null)

const MODE_IDS: TextMode[] = ['raw', 'fast', 'smart', 'rewrite']

interface ModeOption {
  id: TextMode
  label: string
  badge?: string
  badgeTone: 'accent' | 'neutral' | 'warn'
  desc: string
  requiresLLM: boolean
}

const options = computed<ModeOption[]>(() => [
  {
    id: 'raw',
    label: isEn.value ? 'Raw' : '原始识别',
    badge: isEn.value ? 'Zero edit' : '零改动',
    badgeTone: 'neutral',
    desc: isEn.value ? 'Keep original text, no LLM' : '保留原文，零 HTTP / LLM 调用',
    requiresLLM: false
  },
  {
    id: 'fast',
    label: isEn.value ? 'Fast' : '快速纠错',
    badge: isEn.value ? 'Default' : '默认 Fast',
    badgeTone: 'accent',
    desc: isEn.value ? 'Deterministic rules, zero LLM' : '确定性规范化与词典，零 LLM 调用',
    requiresLLM: false
  },
  {
    id: 'smart',
    label: isEn.value ? 'Smart' : '智能纠错',
    badge: isEn.value ? 'Local LLM' : '需本地 LLM',
    badgeTone: props.llmAvailable ? 'neutral' : 'warn',
    desc: props.llmAvailable
      ? isEn.value
        ? 'Local LLM cleanup with fallback'
        : '本地模型纠错，失败自动回退'
      : isEn.value
        ? 'Model not ready (auto-fallback)'
        : '本地模型未就绪（将安全回退）',
    requiresLLM: true
  },
  {
    id: 'rewrite',
    label: isEn.value ? 'Rewrite' : '智能润色',
    badge: isEn.value ? 'Local LLM' : '需本地 LLM',
    badgeTone: props.llmAvailable ? 'neutral' : 'warn',
    desc: props.llmAvailable
      ? isEn.value
        ? 'Style rewriting with protection'
        : '按风格润色，保护关键词汇'
      : isEn.value
        ? 'Model not ready (auto-fallback)'
        : '本地模型未就绪（将安全回退）',
    requiresLLM: true
  }
])

const selectedOption = computed(
  () => options.value.find((opt) => opt.id === props.modelValue) ?? options.value[1]
)

function selectMode(id: TextMode) {
  if (props.disabled) return
  emit('update:modelValue', id)
}

function focusOption(id: TextMode) {
  rootRef.value
    ?.querySelector<HTMLElement>(`[data-testid="mode-option-${id}"]`)
    ?.focus()
}

function onOptionKeydown(event: KeyboardEvent, current: TextMode) {
  if (props.disabled) return
  const index = MODE_IDS.indexOf(current)
  let nextIndex: number | null = null
  switch (event.key) {
    case 'ArrowRight':
    case 'ArrowDown':
      nextIndex = (index + 1) % MODE_IDS.length
      break
    case 'ArrowLeft':
    case 'ArrowUp':
      nextIndex = (index - 1 + MODE_IDS.length) % MODE_IDS.length
      break
    case 'Home':
      nextIndex = 0
      break
    case 'End':
      nextIndex = MODE_IDS.length - 1
      break
    default:
      return
  }
  event.preventDefault()
  const next = MODE_IDS[nextIndex]
  emit('update:modelValue', next)
  focusOption(next)
}

function badgeClass(tone: ModeOption['badgeTone']): string {
  switch (tone) {
    case 'accent':
      return 'bg-[var(--accent-light)] text-[var(--accent)]'
    case 'warn':
      return 'bg-[var(--warn-light)] text-[var(--warn)]'
    default:
      return 'bg-[var(--side)] text-[var(--muted)]'
  }
}
</script>

<template>
  <div ref="rootRef">
    <div
      class="grid gap-2"
      :class="compact ? 'grid-cols-2' : 'grid-cols-2 xl:grid-cols-4'"
      role="radiogroup"
      :aria-label="isEn ? 'Text processing mode' : '文本处理模式'"
    >
      <button
        v-for="opt in options"
        :key="opt.id"
        type="button"
        role="radio"
        :aria-checked="modelValue === opt.id"
        :data-testid="`mode-option-${opt.id}`"
        :disabled="disabled"
        :tabindex="disabled ? -1 : modelValue === opt.id ? 0 : -1"
        class="flex items-center justify-between gap-2 rounded-[var(--radius-control)] border px-3 py-2 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--accent)]"
        :class="
          modelValue === opt.id
            ? 'border-[var(--accent)] bg-[var(--accent-light)]'
            : 'border-[var(--line)] bg-[var(--paper)] hover:bg-[var(--bg)]'
        "
        @click="selectMode(opt.id)"
        @keydown="onOptionKeydown($event, opt.id)"
      >
        <span class="inline-flex min-w-0 items-center gap-1.5 text-sm font-semibold text-[var(--ink)]">
          <FileText v-if="opt.id === 'raw'" class="h-3.5 w-3.5 shrink-0 text-[var(--muted)]" aria-hidden="true" />
          <Zap v-else-if="opt.id === 'fast'" class="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" aria-hidden="true" />
          <Sparkles v-else-if="opt.id === 'smart'" class="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" aria-hidden="true" />
          <Wand2 v-else class="h-3.5 w-3.5 shrink-0 text-[var(--accent)]" aria-hidden="true" />
          <span class="truncate">{{ opt.label }}</span>
        </span>
        <span
          v-if="opt.badge"
          class="shrink-0 rounded-full px-2 py-0.5 text-xs font-medium"
          :class="badgeClass(opt.badgeTone)"
        >
          {{ opt.badge }}
        </span>
      </button>
    </div>
    <p
      v-if="!compact"
      data-testid="mode-description"
      :title="selectedOption.desc"
      class="mt-2 line-clamp-1 text-xs leading-snug text-[var(--muted)]"
    >
      {{ selectedOption.desc }}
    </p>
  </div>
</template>
