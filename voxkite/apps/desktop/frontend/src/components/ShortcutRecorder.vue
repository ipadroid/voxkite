<script setup lang="ts">
import { computed, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  formatHotkeyCaps,
  validateRecordedHotkey,
  useDictationStore
} from '@/stores/dictation'

/**
 * 键帽录入：点击“更改”进入录入（后端隔离全局触发），按一次组合键、以松开确认为准。
 * Esc / 失焦 / 卸载均恢复旧键；冲突或系统保留时说明具体原因并保留旧键；重置恢复默认值。
 * 本组件只发出 update:modelValue，是否保存由父级“保存”流程统一决定（注册失败再回滚）。
 */
const props = withDefaults(
  defineProps<{
    modelValue: string
    label: string
    defaultValue: string
    field: string
    disabled?: boolean
    otherValue?: string
    otherEnabled?: boolean
    otherLabel?: string
  }>(),
  { disabled: false, otherValue: '', otherEnabled: false, otherLabel: '' }
)

const emit = defineEmits<{
  'update:modelValue': [value: string]
}>()

const { t, locale } = useI18n()
const dictationStore = useDictationStore()

const capturing = ref(false)
let disposed = false
let deadline: ReturnType<typeof setTimeout> | undefined
const pendingCaps = ref<string[]>([])
const errorText = ref('')
const changeButtonRef = ref<HTMLButtonElement | null>(null)

// 当前按下的组合候选（松开主键/修饰键时才确认）
let pendingCandidate: string | null = null
let pendingPrimaryKey: string | null = null
let pendingModifierOnly: string | null = null

const shownCaps = computed(() => (capturing.value && pendingCaps.value.length ? pendingCaps.value : formatHotkeyCaps(props.modelValue, locale.value)))

function modifierOnlyFromEvent(key: string, location: number): string | null {
  const k = key.toLowerCase()
  if (k === 'alt') return location === 2 ? 'RightOption' : location === 1 ? 'LeftOption' : 'Option'
  if (k === 'meta') return location === 2 ? 'RightCommand' : location === 1 ? 'LeftCommand' : 'Cmd'
  if (k === 'control') return location === 2 ? 'RightControl' : location === 1 ? 'LeftControl' : 'Ctrl'
  if (k === 'shift') return 'Shift'
  return null
}

function primaryFromEvent(key: string): string | null {
  if (key === ' ' || key === 'Spacebar') return 'Space'
  if (key === 'Enter') return 'Return'
  if (key === 'Backspace' || key === 'Delete') return 'Backspace'
  if (/^F([1-9]|1[0-2])$/i.test(key)) return key.toUpperCase()
  if (/^[a-z0-9]$/i.test(key)) return key.toUpperCase()
  return null
}

function modifiersFromEvent(ev: KeyboardEvent): string[] {
  const mods: string[] = []
  if (ev.altKey) mods.push('Option')
  if (ev.metaKey) mods.push('Cmd')
  if (ev.ctrlKey) mods.push('Ctrl')
  if (ev.shiftKey) mods.push('Shift')
  return mods
}

function candidateCaps(candidate: string | null): string[] {
  if (!candidate) return []
  return formatHotkeyCaps(candidate, locale.value)
}

function errorMessageFor(code: string): string {
  if (code === 'duplicate') {
    return props.otherLabel
      ? t('recorder.duplicate', { other: props.otherLabel })
      : t('recorder.duplicateGeneric')
  }
  if (code.startsWith('reserved_')) {
    const key = code.slice('reserved_'.length)
    return t(`recorder.reserved.${key}`, key)
  }
  const keys: Record<string, string> = {
    empty: 'recorder.invalidEmpty',
    single_key: 'recorder.invalidSingle',
    unknown_modifier: 'recorder.invalidModifier',
    invalid_key: 'recorder.invalidKey'
  }
  return t(keys[code] ?? 'recorder.invalidGeneric', code)
}

async function finishCapture() {
  capturing.value = false
  pendingCandidate = null
  pendingPrimaryKey = null
  pendingModifierOnly = null
  pendingCaps.value = []
  removeWindowListeners()
  const ok = await dictationStore.setShortcutCapture(false)
  if (!ok) {
    errorText.value = t('recorder.captureUnavailable')
  }
  changeButtonRef.value?.focus()
}

async function cancelCapture() {
  // Esc / 失焦 / 放弃：不发出新值，旧键保持不变
  errorText.value = ''
  await finishCapture()
  errorText.value = ''
}

async function confirmCandidate(candidate: string) {
  const verdict = validateRecordedHotkey(candidate, {
    value: props.otherValue ?? '',
    enabled: props.otherEnabled ?? false
  })
  if (!verdict.ok) {
    errorText.value = errorMessageFor(verdict.code)
    await finishCapture()
    // 冲突原因已呈现，恢复焦点后仍保留原因供查看
    return
  }
  errorText.value = ''
  capturing.value = false
  removeWindowListeners()
  const ok = await dictationStore.setShortcutCapture(false)
  pendingCandidate = null
  pendingPrimaryKey = null
  pendingModifierOnly = null
  pendingCaps.value = []
  if (disposed) return
  if (!ok) {
    errorText.value = t('recorder.captureUnavailable')
    changeButtonRef.value?.focus()
    return
  }
  emit('update:modelValue', candidate)
  changeButtonRef.value?.focus()
}

function handleKeydown(ev: KeyboardEvent) {
  if (!capturing.value) return
  if (ev.key === 'Escape') {
    ev.preventDefault()
    ev.stopPropagation()
    void cancelCapture()
    return
  }
  ev.preventDefault()
  ev.stopPropagation()
  if (ev.repeat) return
  const modifierOnly = modifierOnlyFromEvent(ev.key, ev.location)
  if (modifierOnly) {
    pendingModifierOnly = modifierOnly
    pendingPrimaryKey = null
    pendingCandidate = modifierOnly
    pendingCaps.value = candidateCaps(modifierOnly)
    return
  }
  const primary = primaryFromEvent(ev.key)
  if (!primary) {
    pendingCandidate = null
    pendingPrimaryKey = null
    pendingCaps.value = modifiersFromEvent(ev).map((m) => formatHotkeyCaps(m, locale.value)[0] ?? m)
    return
  }
  const mods = modifiersFromEvent(ev)
  pendingPrimaryKey = primary
  pendingModifierOnly = null
  if (mods.length === 0) {
    pendingCandidate = null
    pendingCaps.value = candidateCaps(primary)
    return
  }
  pendingCandidate = [...mods, primary].join('+')
  pendingCaps.value = candidateCaps(pendingCandidate)
}

function handleKeyup(ev: KeyboardEvent) {
  if (!capturing.value) return
  ev.preventDefault()
  ev.stopPropagation()
  if (!pendingCandidate) return
  const releasedModifierOnly = modifierOnlyFromEvent(ev.key, ev.location)
  const releasedPrimary = primaryFromEvent(ev.key)
  const modifierReleased =
    releasedModifierOnly !== null && pendingModifierOnly !== null && releasedModifierOnly === pendingModifierOnly
  const primaryReleased =
    releasedPrimary !== null && pendingPrimaryKey !== null && releasedPrimary === pendingPrimaryKey
  if (modifierReleased || primaryReleased) {
    const candidate = pendingCandidate
    void confirmCandidate(candidate)
  }
}

function handleBlur() {
  if (!capturing.value) return
  void cancelCapture()
}

function handleVisibility() {
  if (document.visibilityState === 'hidden' && capturing.value) {
    void cancelCapture()
  }
}

function addWindowListeners() {
  window.addEventListener('keydown', handleKeydown, true)
  window.addEventListener('keyup', handleKeyup, true)
  window.addEventListener('blur', handleBlur)
  document.addEventListener('visibilitychange', handleVisibility)
}

function removeWindowListeners() {
  clearTimeout(deadline)
  window.removeEventListener('keydown', handleKeydown, true)
  window.removeEventListener('keyup', handleKeyup, true)
  window.removeEventListener('blur', handleBlur)
  document.removeEventListener('visibilitychange', handleVisibility)
}

async function startCapture() {
  if (props.disabled || capturing.value) return
  errorText.value = ''
  const started = Date.now()
  const ok = await dictationStore.setShortcutCapture(true)
  const remaining = 25000 - (Date.now() - started)
  if (disposed || remaining <= 0 || document.visibilityState === 'hidden') {
    if (ok) await dictationStore.setShortcutCapture(false)
    return
  }
  if (!ok) {
    errorText.value =
      dictationStore.shortcutCaptureError === 'SHORTCUT_CAPTURE_UNAVAILABLE'
        ? t('recorder.captureUnavailable')
        : t('recorder.captureBusy')
    return
  }
  deadline = setTimeout(() => void cancelCapture(), remaining)
  capturing.value = true
  pendingCandidate = null
  pendingPrimaryKey = null
  pendingModifierOnly = null
  pendingCaps.value = []
  addWindowListeners()
}

function resetToDefault() {
  if (props.disabled || capturing.value) return
  errorText.value = ''
  emit('update:modelValue', props.defaultValue)
}

onUnmounted(() => {
  disposed = true
  if (capturing.value) {
    capturing.value = false
    removeWindowListeners()
    void dictationStore.setShortcutCapture(false)
  }
})
</script>

<template>
  <div :data-testid="`${field}-recorder`" class="space-y-2">
    <div class="flex flex-wrap items-center gap-2">
      <span :id="`${field}-caps`" :data-testid="`${field}-caps`" class="inline-flex flex-wrap items-center gap-1" role="status" :aria-label="`${label}: ${shownCaps.join('+')}`">
        <template v-for="(cap, idx) in shownCaps" :key="idx">
          <span v-if="idx" aria-hidden="true">+</span>
          <kbd
            class="rounded border border-[var(--line)] bg-[var(--paper)] px-2 py-1 font-mono text-xs font-semibold text-[var(--ink)]"
          >
            {{ cap }}
          </kbd>
        </template>
        <span v-if="shownCaps.length === 0" class="text-xs text-[var(--muted)]">{{ t('recorder.notSet') }}</span>
      </span>
      <button
        v-if="!capturing"
        ref="changeButtonRef"
        type="button"
        :data-testid="`${field}-change-btn`"
        :disabled="disabled"
        class="cursor-pointer rounded-md border border-[var(--line)] bg-[var(--paper)] px-2.5 py-1 text-xs font-medium text-[var(--ink)] hover:bg-[var(--bg)] disabled:opacity-50"
        @click="startCapture"
      >
        {{ t('recorder.change') }}
      </button>
      <button
        v-else
        type="button"
        :data-testid="`${field}-cancel-btn`"
        class="cursor-pointer rounded-md border border-[var(--line)] bg-[var(--paper)] px-2.5 py-1 text-xs font-medium text-[var(--ink)] hover:bg-[var(--bg)]"
        @click="cancelCapture"
      >
        {{ t('recorder.cancelCapture') }}
      </button>
      <button
        type="button"
        :data-testid="`${field}-reset-btn`"
        :disabled="disabled || capturing"
        class="cursor-pointer text-xs font-medium text-[var(--accent)] hover:underline disabled:opacity-50"
        @click="resetToDefault"
      >
        {{ t('recorder.reset') }}
      </button>
    </div>
    <p v-if="capturing" class="text-xs text-[var(--accent)]" role="status">
      {{ t('recorder.pressHint') }}
    </p>
    <p v-if="errorText" :data-testid="`${field}-error`" class="text-xs text-[var(--danger)]" role="alert">
      {{ errorText }}
    </p>
  </div>
</template>
