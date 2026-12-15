<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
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

const options = computed(() => [
  { id: 'raw', label: isEn.value ? 'Keep original' : '保留原文', badge: '', desc: isEn.value ? 'Transcribe without changes.' : '只转写，不修改内容。' },
  { id: 'fast', label: isEn.value ? 'Quick fix' : '快速纠错', badge: isEn.value ? 'Default' : '默认',
    desc: isEn.value ? 'Local rules for punctuation and filler words.' : '用本地规则处理口头语和标点。' },
  { id: 'smart', label: isEn.value ? 'Smart fix' : '智能纠错', badge: isEn.value ? 'Local text model' : '需要本地文本模型',
    desc: props.llmAvailable ? (isEn.value ? 'Correct wording using context.' : '用本地模型结合上下文修正用词。')
      : (isEn.value ? 'The text model is unavailable.' : '本地文本模型暂不可用。') },
  { id: 'rewrite', label: isEn.value ? 'Polish' : '智能润色', badge: isEn.value ? 'Local text model' : '需要本地文本模型',
    desc: props.llmAvailable ? (isEn.value ? 'Improve clarity while preserving selected terms.' : '用本地模型整理语句，让表达更流畅。')
      : (isEn.value ? 'The text model is unavailable.' : '本地文本模型暂不可用。') }
] as const)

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

</script>

<template>
  <div ref="rootRef">
    <div :class="compact ? 'tiles' : 'segmented'" role="radiogroup"
      :aria-label="isEn ? 'Text processing mode' : '文字处理'">
      <button v-for="opt in options" :key="opt.id" type="button" role="radio"
        :aria-checked="modelValue === opt.id" :data-testid="'mode-option-' + opt.id"
        :disabled="disabled" :tabindex="disabled ? -1 : modelValue === opt.id ? 0 : -1"
        :title="opt.desc" @click="selectMode(opt.id)" @keydown="onOptionKeydown($event, opt.id)">
        <span>{{ opt.label }}</span>
        <span v-if="opt.badge" class="sr-only">{{ opt.badge }}</span>
        <span v-if="compact" class="block mt-1 text-xs font-normal text-[var(--muted)]">{{ opt.desc }}</span>
      </button>
    </div>
    <p v-if="!compact" data-testid="mode-description" class="mt-2 text-xs text-[var(--muted)]">
      {{ selectedOption.desc }}
    </p>
  </div>
</template>

<style scoped>
.tiles { display:grid; grid-template-columns:repeat(auto-fit,minmax(min(100%,17rem),1fr)); gap:15px; }
.tiles button { position:relative; padding:18px 18px 18px 48px; font-size:var(--text-body); font-weight:500;
  text-align:left; border:1px solid var(--line-strong); border-radius:14px; }
.tiles button[aria-checked=true] { background:var(--accent-light); border-color:var(--accent); color:var(--accent); }
.tiles button::before { content:""; width:17px; height:17px; border:1px solid var(--line-strong); border-radius:50%;
  position:absolute; left:18px; top:20px; background:var(--bg); }
.tiles button[aria-checked=true]::before { border:5px solid var(--solid); background:white; }
</style>
