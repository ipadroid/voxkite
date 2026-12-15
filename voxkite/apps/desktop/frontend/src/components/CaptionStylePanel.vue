<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Captions, ChevronDown } from 'lucide-vue-next'
import { asrMessages } from '@/locales/asr'
import {
  clampCaptionFontSize,
  clampCaptionLines,
  clampCaptionOpacity,
  type CaptionMode,
  type CaptionStyle
} from '@/stores/speech'

const props = withDefaults(
  defineProps<{
    streamingHint: string
    mode: CaptionMode
    captionStyle: CaptionStyle
    fontSize: number
    opacity: number
    lines: number
    disabled?: boolean
  }>(),
  { disabled: false }
)

const emit = defineEmits<{
  'update:mode': [value: CaptionMode]
  'update:captionStyle': [value: CaptionStyle]
  'update:fontSize': [value: number]
  'update:opacity': [value: number]
  'update:lines': [value: number]
}>()

const { locale } = useI18n()
const msg = computed(() => (locale.value === 'en' ? asrMessages.en : asrMessages['zh-CN']))

// 默认折叠收纳：模式切换与当前模式提示常驻首行，外观控件与预览展开后才出现，避免首屏拥挤
const expanded = ref(false)

const styleOptions = computed<Array<{ value: CaptionStyle; label: string; swatch: string }>>(() => [
  { value: 'capsule', label: msg.value.captionStyleCapsule, swatch: 'background: rgba(17,24,39,0.92); border-radius: 999px;' },
  { value: 'ink', label: msg.value.captionStyleInk, swatch: 'background: rgba(0,0,0,0.95); border-radius: 4px;' },
  { value: 'frost', label: msg.value.captionStyleFrost, swatch: 'background: rgba(255,255,255,0.75); border: 1px solid rgba(17,24,39,0.18); border-radius: 10px;' },
  { value: 'blue', label: msg.value.captionStyleBlue, swatch: 'background: rgba(36,88,214,0.95); border-radius: 10px;' }
])

const previewStyle = computed(() => {
  const alpha = clampCaptionOpacity(props.opacity) / 100
  const clampedFontSize = clampCaptionFontSize(props.fontSize)
  const clampedLines = clampCaptionLines(props.lines)
  const appearance: Record<CaptionStyle, { backgroundColor: string; color: string; borderRadius: string }> = {
    capsule: { backgroundColor: `rgba(17, 24, 39, ${alpha})`, color: '#FFFFFF', borderRadius: '999px' },
    ink: { backgroundColor: `rgba(0, 0, 0, ${alpha})`, color: '#FFFFFF', borderRadius: '6px' },
    frost: {
      backgroundColor: `rgba(255, 255, 255, ${alpha})`,
      color: '#111827',
      borderRadius: '12px'
    },
    blue: { backgroundColor: `rgba(36, 88, 214, ${alpha})`, color: '#FFFFFF', borderRadius: '12px' }
  }
  return {
    ...appearance[props.captionStyle],
    fontSize: `${clampedFontSize}px`,
    lineHeight: 1.35,
    padding: '0.45em 1.1em',
    maxWidth: '100%',
    textAlign: 'center' as const,
    overflow: 'hidden',
    display: '-webkit-box',
    WebkitLineClamp: String(clampedLines),
    WebkitBoxOrient: 'vertical' as const,
    overflowWrap: 'anywhere' as const,
    ...(props.captionStyle === 'frost' ? { backdropFilter: 'blur(8px)', WebkitBackdropFilter: 'blur(8px)' } : {})
  }
})

function onRangeInput(event: Event, emitFn: (value: number) => void) {
  emitFn(Number((event.target as HTMLInputElement).value))
}
</script>

<template>
  <section
    data-testid="caption-panel"
    class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] px-3 py-2.5"
    :aria-label="msg.captionPanelTitle"
  >
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex min-w-0 flex-wrap items-center gap-2">
        <span class="flex items-center gap-1.5 text-xs font-semibold text-[var(--ink)]">
          <Captions class="h-4 w-4 shrink-0 text-[var(--accent)]" />
          {{ msg.captionPanelTitle }}
        </span>
        <div class="flex gap-1" role="group" :aria-label="msg.captionMode">
          <button
            type="button"
            data-testid="caption-mode-streaming"
            :disabled="disabled"
            :aria-pressed="mode === 'streaming'"
            class="whitespace-normal rounded-[var(--radius-control)] border px-2.5 py-1 text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-60"
            :class="
              mode === 'streaming'
                ? 'border-[var(--accent)] bg-[var(--accent-light)] text-[var(--accent)]'
                : 'border-[var(--line)] bg-[var(--paper)] text-[var(--ink)] hover:bg-[var(--bg)]'
            "
            @click="emit('update:mode', 'streaming')"
          >
            {{ msg.captionModeStreaming }}
          </button>
          <button
            type="button"
            data-testid="caption-mode-segmented"
            :disabled="disabled"
            :aria-pressed="mode === 'segmented'"
            class="whitespace-normal rounded-[var(--radius-control)] border px-2.5 py-1 text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-60"
            :class="
              mode === 'segmented'
                ? 'border-[var(--accent)] bg-[var(--accent-light)] text-[var(--accent)]'
                : 'border-[var(--line)] bg-[var(--paper)] text-[var(--ink)] hover:bg-[var(--bg)]'
            "
            @click="emit('update:mode', 'segmented')"
          >
            {{ msg.captionModeSegmented }}
          </button>
        </div>
      </div>
      <button
        type="button"
        data-testid="caption-panel-toggle"
        class="flex shrink-0 items-center gap-1 text-xs font-medium text-[var(--muted)] hover:text-[var(--ink)]"
        :aria-expanded="expanded"
        :aria-label="expanded ? msg.captionCollapse : msg.captionExpand"
        @click="expanded = !expanded"
      >
        <ChevronDown class="h-4 w-4 transition-transform" :class="{ 'rotate-180': expanded }" />
        <span class="sr-only">{{ expanded ? msg.captionCollapse : msg.captionExpand }}</span>
      </button>
    </div>

    <p data-testid="caption-mode-hint" class="mt-1.5 text-xs leading-relaxed text-[var(--muted)]">
      {{ mode === 'streaming' ? streamingHint : msg.captionModeSegmentedHint }}
    </p>

    <div v-if="expanded" class="mt-3 space-y-3">
      <div>
        <span class="mb-1.5 block text-xs font-medium text-[var(--muted)]">{{ msg.captionStyle }}</span>
        <div class="grid grid-cols-4 gap-1.5" role="group" :aria-label="msg.captionStyle">
          <button
            v-for="option in styleOptions"
            :key="option.value"
            type="button"
            :data-testid="`caption-style-${option.value}`"
            :disabled="disabled"
            :aria-pressed="captionStyle === option.value"
            class="flex flex-col items-center gap-1 rounded-[var(--radius-control)] border px-1.5 py-1.5 text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-60"
            :class="
              captionStyle === option.value
                ? 'border-[var(--accent)] bg-[var(--accent-light)] text-[var(--accent)]'
                : 'border-[var(--line)] bg-[var(--paper)] text-[var(--ink)] hover:bg-[var(--bg)]'
            "
            @click="emit('update:captionStyle', option.value)"
          >
            <span class="block h-3.5 w-full" :style="option.swatch" aria-hidden="true" />
            <span class="whitespace-normal leading-tight">{{ option.label }}</span>
          </button>
        </div>
      </div>

      <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <label class="block text-xs font-medium text-[var(--muted)]">
          {{ msg.captionFontSize }} · {{ fontSize }}px
          <input
            type="range"
            data-testid="caption-font-size"
            min="16"
            max="36"
            step="1"
            :value="fontSize"
            :disabled="disabled"
            class="mt-1 w-full accent-[#2458D6] disabled:cursor-not-allowed"
            @input="onRangeInput($event, (v) => emit('update:fontSize', v))"
          />
        </label>
        <label class="block text-xs font-medium text-[var(--muted)]">
          {{ msg.captionOpacity }} · {{ opacity }}%
          <input
            type="range"
            data-testid="caption-opacity"
            min="40"
            max="100"
            step="1"
            :value="opacity"
            :disabled="disabled"
            class="mt-1 w-full accent-[#2458D6] disabled:cursor-not-allowed"
            @input="onRangeInput($event, (v) => emit('update:opacity', v))"
          />
        </label>
      </div>

      <div>
        <span class="mb-1.5 block text-xs font-medium text-[var(--muted)]">{{ msg.captionLines }}</span>
        <div class="flex gap-1.5" role="group" :aria-label="msg.captionLines">
          <button
            v-for="lineCount in [1, 2, 3]"
            :key="lineCount"
            type="button"
            :data-testid="`caption-lines-${lineCount}`"
            :disabled="disabled"
            :aria-pressed="lines === lineCount"
            class="rounded-[var(--radius-control)] border px-3 py-1 text-xs font-medium transition-colors disabled:cursor-not-allowed disabled:opacity-60"
            :class="
              lines === lineCount
                ? 'border-[var(--accent)] bg-[var(--accent-light)] text-[var(--accent)]'
                : 'border-[var(--line)] bg-[var(--paper)] text-[var(--ink)] hover:bg-[var(--bg)]'
            "
            @click="emit('update:lines', lineCount)"
          >
            {{ lineCount }}
          </button>
        </div>
      </div>

      <div>
        <span class="mb-1.5 block text-xs font-medium text-[var(--muted)]">{{ msg.captionPreview }}</span>
        <div
          class="flex items-center justify-center rounded-[var(--radius-control)] px-4 py-6"
          style="background: linear-gradient(135deg, #334155 0%, #2458d6 55%, #0ea5a4 100%)"
        >
          <p data-testid="caption-preview" :style="previewStyle">{{ msg.captionPreviewText }}</p>
        </div>
      </div>

      <p v-if="disabled" class="text-xs leading-relaxed text-[var(--muted)]">{{ msg.captionLockedHint }}</p>
    </div>
  </section>
</template>
