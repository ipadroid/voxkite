<script setup lang="ts">
import { computed, nextTick, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, Check, Keyboard, RotateCcw } from 'lucide-vue-next'
import VoiceCommandsPhrases from '@/components/VoiceCommandsPhrases.vue'
import VoicePhraseEditor from '@/components/VoicePhraseEditor.vue'
import WakeWordCard from '@/components/WakeWordCard.vue'
import { dictationMessages } from '@/locales/dictation'
import { formatHotkeyLabel, useDictationStore } from '@/stores/dictation'
import type { VoiceCommandLanguage } from '@/types/preferences'

const emit = defineEmits<{ 'open-hotkeys': [] }>()

const { locale } = useI18n()
const store = useDictationStore()
const root = ref<HTMLElement | null>(null)
const phraseEditorOpen = ref(false)
const phraseFocusTarget = ref<'wake' | 'commands'>('wake')

function openPhraseEditor(target: 'wake' | 'commands') {
  phraseFocusTarget.value = target
  phraseEditorOpen.value = true
}

onMounted(() => {
  void store.loadVoicePhrases()
})

const msg = computed(() =>
  locale.value.startsWith('en') ? dictationMessages.en : dictationMessages['zh-CN']
)
const en = computed(() => locale.value.startsWith('en'))

const languageOptions = computed<ReadonlyArray<{ value: VoiceCommandLanguage; label: string }>>(() => [
  { value: 'zh', label: msg.value.voiceCommands.options.zh },
  { value: 'en', label: msg.value.voiceCommands.options.en },
  { value: 'zh-en', label: msg.value.voiceCommands.options['zh-en'] }
])

const isBusy = computed(() => store.voiceCommandsLoading || store.voiceCommandsSaving)
const showRetry = computed(
  () => store.voiceCommandsError !== null && store.lastAttemptedVoiceCommands !== null
)

const savedHotkey = computed(() => store.lastSavedHotkey)
const hotkeyLabel = computed(() =>
  formatHotkeyLabel(savedHotkey.value.toggleHotkey, en.value ? 'en' : 'zh-CN')
)
const hotkeyGuide = computed(() =>
  msg.value.voiceCommands.hotkeyStart.replace(/\{hotkey\}/g, hotkeyLabel.value)
)

const errorText = computed(() => {
  switch (store.voiceCommandsError) {
    case 'unsupported':
      return msg.value.voiceCommands.unsupported
    case 'failed':
      return store.voiceCommandsErrorDetail
        ? msg.value.voiceCommands.saveFailed +
            ' (' + msg.value.voiceCommands.saveFailedDetail + ': ' + store.voiceCommandsErrorDetail + ')'
        : msg.value.voiceCommands.saveFailed
    default:
      return ''
  }
})

function onToggleEnabled(event: Event) {
  const target = event.target as HTMLInputElement
  if (isBusy.value) {
    target.checked = store.voiceCommandsEnabled
    return
  }
  const desired = target.checked
  void store.setVoiceCommandsEnabled(desired).then((ok) => {
    if (!ok) {
      target.checked = store.voiceCommandsEnabled
    }
  })
}

function chooseLanguage(value: VoiceCommandLanguage) {
  if (isBusy.value || !store.voiceCommandsEnabled) return
  if (value === store.voiceCommands && store.voiceCommandsError === null) return
  void store.saveVoiceCommands(value)
}

async function onKeydown(event: KeyboardEvent, index: number) {
  if (isBusy.value || !store.voiceCommandsEnabled) return
  const count = languageOptions.value.length
  let next: number
  switch (event.key) {
    case 'ArrowRight':
    case 'ArrowDown':
      next = (index + 1) % count
      break
    case 'ArrowLeft':
    case 'ArrowUp':
      next = (index + count - 1) % count
      break
    case 'Home':
      next = 0
      break
    case 'End':
      next = count - 1
      break
    default:
      return
  }
  event.preventDefault()
  const target = languageOptions.value[next]
  const origin = event.currentTarget
  await store.saveVoiceCommands(target.value)
  await nextTick()
  if (document.activeElement !== origin && document.activeElement !== document.body) return
  root.value
    ?.querySelector<HTMLElement>('[role="radio"][aria-checked="true"]')
    ?.focus()
}
</script>

<template>
  <section ref="root" data-testid="voice-commands-panel" class="voice-panel" :aria-label="msg.voiceCommands.title">
    <div class="voice-head">
      <h2 class="v-text-body font-semibold text-[var(--ink)]">{{ msg.voiceCommands.title }}</h2>
      <p class="voice-copy mt-1 text-xs text-[var(--muted)]">{{ msg.voiceCommands.intro }}</p>
    </div>

    <WakeWordCard @edit-phrases="openPhraseEditor" />

    <VoicePhraseEditor
      v-if="phraseEditorOpen"
      :focus-target="phraseFocusTarget"
      @close="phraseEditorOpen = false"
    />

    <div v-if="store.voiceCommandsLoadFailed" class="voice-error" role="alert" data-testid="voice-commands-load-error">
      <p class="voice-copy text-sm">{{ msg.voiceCommands.loadFailed }}</p>
      <button type="button" class="v-btn v-btn-secondary" data-testid="voice-commands-reload"
        :disabled="isBusy" @click="store.loadConfig()">
        <RotateCcw :size="15" aria-hidden="true" />
        {{ msg.voiceCommands.retry }}
      </button>
    </div>

    <div v-else class="pref-row voice-master-row">
      <div class="min-w-0">
        <label for="voice-commands-switch" class="text-sm font-medium text-[var(--ink)]">
          {{ msg.voiceCommands.masterLabel }}
        </label>
        <p class="voice-copy mt-1 text-xs text-[var(--muted)]">{{ msg.voiceCommands.masterDesc }}</p>
      </div>
      <input
        id="voice-commands-switch"
        type="checkbox"
        class="v-switch shrink-0"
        data-testid="voice-commands-switch"
        :checked="store.voiceCommandsEnabled"
        :disabled="isBusy"
        :aria-label="msg.voiceCommands.masterLabel"
        @change="onToggleEnabled"
      />
    </div>

    <p
      v-if="store.voiceCommandsLoading"
      data-testid="voice-commands-loading"
      class="text-xs text-[var(--muted)]"
      role="status"
    >
      {{ msg.voiceCommands.loading }}
    </p>
    <p
      v-else-if="store.voiceCommandsSaving"
      data-testid="voice-commands-saving"
      class="text-xs text-[var(--muted)]"
      role="status"
    >
      {{ msg.voiceCommands.saving }}
    </p>

    <div v-if="!store.voiceCommandsLoadFailed && store.voiceCommandsEnabled" class="voice-selector">
      <span class="text-sm font-medium text-[var(--ink)]">{{ msg.voiceCommands.selectorLabel }}</span>
      <div
        role="radiogroup"
        data-testid="voice-commands-options"
        :aria-label="msg.voiceCommands.selectorLabel"
        class="voice-options"
      >
        <button
          v-for="(opt, index) in languageOptions"
          :key="opt.value"
          type="button"
          role="radio"
          :aria-checked="store.voiceCommands === opt.value"
          :aria-label="opt.label"
          :data-testid="'voice-commands-option-' + opt.value"
          :tabindex="store.voiceCommands === opt.value ? 0 : -1"
          :disabled="isBusy"
          class="voice-option"
          @click="chooseLanguage(opt.value)"
          @keydown="onKeydown($event, index)"
        >
          <Check v-if="store.voiceCommands === opt.value" :size="15" aria-hidden="true" />
          <span>{{ opt.label }}</span>
        </button>
      </div>
    </div>

    <div v-if="!store.voiceCommandsLoadFailed && store.voiceCommandsError" data-testid="voice-commands-error" role="alert" class="voice-error">
      <p class="voice-copy min-w-0 flex-1 text-xs">{{ errorText }}</p>
      <button
        v-if="showRetry"
        type="button"
        data-testid="voice-commands-retry"
        class="v-btn v-btn-secondary"
        @click="store.retryVoiceCommands()"
      >
        <RotateCcw :size="15" aria-hidden="true" />
        {{ msg.voiceCommands.retry }}
      </button>
    </div>

    <template v-if="!store.voiceCommandsLoading && !store.voiceCommandsLoadFailed">
      <div v-if="store.voiceCommandsEnabled || !savedHotkey.toggleEnabled" data-testid="voice-commands-guide" class="voice-card">
        <template v-if="savedHotkey.toggleEnabled">
          <h3 class="text-sm font-semibold text-[var(--ink)]">{{ msg.voiceCommands.hotkeyStartTitle }}</h3>
          <p data-testid="voice-commands-hotkey-guide" class="voice-copy mt-2 text-sm text-[var(--ink)]">
            {{ hotkeyGuide }}
          </p>
        </template>
        <div v-else data-testid="voice-commands-hotkey-disabled" class="flex flex-col gap-2">
          <h3 class="flex items-center gap-2 text-sm font-semibold text-[var(--warn)]">
            <AlertTriangle :size="16" aria-hidden="true" />
            {{ msg.voiceCommands.hotkeyDisabledTitle }}
          </h3>
          <p class="voice-copy text-sm text-[var(--muted)]">{{ msg.voiceCommands.hotkeyDisabled }}</p>
          <div>
            <button
              type="button"
              data-testid="voice-commands-open-hotkeys"
              class="v-btn v-btn-secondary"
              @click="emit('open-hotkeys')"
            >
              <Keyboard :size="15" aria-hidden="true" />
              {{ msg.voiceCommands.openHotkeys }}
            </button>
          </div>
        </div>
      </div>

      <p
        v-if="!store.voiceCommandsEnabled"
        data-testid="voice-commands-off-hint"
        class="voice-copy text-sm text-[var(--muted)]"
      >
        {{ msg.voiceCommands.offHint }}
      </p>
      <VoiceCommandsPhrases v-else :language="store.voiceCommands" @edit-phrases="openPhraseEditor" />

      <div v-if="store.voiceCommandsEnabled" data-testid="voice-commands-tips" class="voice-card">
        <h3 class="text-sm font-semibold text-[var(--ink)]">{{ msg.voiceCommands.tipsTitle }}</h3>
        <ul class="voice-copy mt-2 list-disc space-y-1.5 pl-5 text-xs text-[var(--muted)]">
          <li>{{ msg.voiceCommands.pauseTip }}</li>
          <li>{{ msg.voiceCommands.scopeTip }}</li>
          <li>{{ msg.voiceCommands.modelTip }}</li>
        </ul>
      </div>

      <p data-testid="voice-commands-next-toggle" class="voice-copy text-xs text-[var(--muted)]">
        {{ msg.voiceCommands.nextToggleNote }}
      </p>
    </template>
  </section>
</template>

<style scoped>
.voice-panel { display: flex; flex-direction: column; gap: 1rem; padding-top: .75rem; min-width: 0; }
.voice-head, .voice-master-row, .voice-selector, .voice-card, .voice-error { min-width: 0; }
.voice-master-row { display: flex; align-items: center; justify-content: space-between; gap: 1rem; }
.voice-selector { display: flex; flex-direction: column; gap: .5rem; }
.voice-options {
  display: flex; flex-wrap: wrap; gap: .25rem; padding: .25rem;
  width: fit-content; max-width: 100%; background: var(--well); border-radius: 12px;
}
.voice-option {
  display: inline-flex; align-items: center; justify-content: center; gap: .375rem;
  min-height: 2.5rem; max-width: 100%; padding: .45rem .9rem; border-radius: 9px;
  color: var(--muted); font-size: .875rem; font-weight: 450; line-height: 1.3;
  white-space: normal; text-align: center; overflow-wrap: anywhere; cursor: pointer;
}
.voice-option:hover:not(:disabled) { color: var(--accent); }
.voice-option:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.voice-option[aria-checked="true"] {
  background: var(--chip); color: var(--ink);
  box-shadow: 0 1px 3px #111D3620, 0 0 0 1px #131D3505; font-weight: 600;
}
.voice-option[aria-checked="true"] svg { color: var(--accent); }
.voice-option:disabled { opacity: .6; cursor: not-allowed; }
.voice-error {
  display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: .5rem;
  padding: .75rem; border: 1px solid var(--danger-line); border-radius: .75rem;
  background: var(--danger-light); color: var(--danger);
}
.voice-card {
  padding: 1rem; border: 1px solid var(--line); border-radius: .75rem;
  background: var(--surface);
}
.voice-copy { overflow-wrap: anywhere; word-break: break-word; line-height: 1.55; }
@container (max-width: 40rem) {
  .voice-options { width: 100%; }
  .voice-option { flex: 1 1 7rem; }
  .voice-card { padding: .85rem; }
}
</style>
