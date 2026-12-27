<script setup lang="ts">
import { computed, nextTick, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RotateCcw, Save, X } from 'lucide-vue-next'
import { dictationMessages } from '@/locales/dictation'
import { useDictationStore } from '@/stores/dictation'
import type { VoicePhrases } from '@/types/dictation'

const props = defineProps<{
  focusTarget?: 'wake' | 'commands'
}>()

const emit = defineEmits<{
  close: []
}>()

const { locale } = useI18n()
const store = useDictationStore()
const root = ref<HTMLElement | null>(null)

const msg = computed(() =>
  locale.value.startsWith('en') ? dictationMessages.en : dictationMessages['zh-CN']
)
const phraseMsg = computed(() => msg.value.voiceCommands.customPhrases)

const displayLanguage = computed(() =>
  store.voiceCommandsEnabled ? store.voiceCommands : store.voiceCommandLanguage
)
const showZh = computed(() => displayLanguage.value === 'zh' || displayLanguage.value === 'zh-en')
const showEn = computed(() => displayLanguage.value === 'en' || displayLanguage.value === 'zh-en')

const draft = reactive<VoicePhrases>({
  zh: { wake: '', finish: '', cancel: '' },
  en: { wake: '', finish: '', cancel: '' }
})

function syncDraftFromStore() {
  const src = store.voicePhrasesConfig?.current
  if (src) {
    draft.zh.wake = src.zh.wake
    draft.zh.finish = src.zh.finish
    draft.zh.cancel = src.zh.cancel
    draft.en.wake = src.en.wake
    draft.en.finish = src.en.finish
    draft.en.cancel = src.en.cancel
    return
  }
  draft.zh.wake = store.wakeStatus?.zhPhrase ?? phraseMsg.value.placeholders.zhWake
  draft.zh.finish = '结束输入'
  draft.zh.cancel = '取消输入'
  draft.en.wake = store.wakeStatus?.enPhrase ?? phraseMsg.value.placeholders.enWake
  draft.en.finish = 'Finish dictation'
  draft.en.cancel = 'Cancel dictation'
}

watch(
  () => store.voicePhrasesConfig,
  () => {
    if (!store.voicePhrasesSaving && !store.voicePhrasesError) syncDraftFromStore()
  },
  { immediate: true }
)

const isBusy = computed(() => store.voicePhrasesLoading || store.voicePhrasesSaving)
const canSave = computed(
  () =>
    store.voicePhrasesSupported &&
    !store.voicePhrasesLoadFailed &&
    !isBusy.value
)

const fieldErrorText = computed(() => {
  const code = store.voicePhrasesError
  if (
    code === 'invalid' ||
    code === 'duplicate' ||
    code === 'model' ||
    code === 'pronunciation' ||
    code === 'storage'
  ) {
    return phraseMsg.value.errors[code]
  }
  return ''
})

function isFieldInvalid(field: string): boolean {
  return Boolean(fieldErrorText.value) && store.voicePhrasesErrorField === field
}

const bannerErrorText = computed(() => {
  if (!store.voicePhrasesSupported || store.voicePhrasesError === 'unsupported') {
    return phraseMsg.value.unsupported
  }
  if (store.voicePhrasesLoadFailed) {
    return store.voicePhrasesErrorDetail
      ? `${phraseMsg.value.loadFailed} (${phraseMsg.value.detailLabel}: ${store.voicePhrasesErrorDetail})`
      : phraseMsg.value.loadFailed
  }
  // 字段级错误在对应输入框下方精准定位；无字段定位时在顶部提示
  if (fieldErrorText.value && !store.voicePhrasesErrorField) {
    return fieldErrorText.value
  }
  if (store.voicePhrasesError === 'failed') {
    return store.voicePhrasesErrorDetail
      ? `${phraseMsg.value.saveFailed} (${phraseMsg.value.detailLabel}: ${store.voicePhrasesErrorDetail})`
      : phraseMsg.value.saveFailed
  }
  return ''
})

async function focusField(field: string) {
  await nextTick()
  root.value?.querySelector<HTMLInputElement>(`[data-testid="phrase-input-${field}"]`)?.focus()
}

async function onSave() {
  if (!canSave.value) return
  const ok = await store.saveVoicePhrases({
    zh: { wake: draft.zh.wake, finish: draft.zh.finish, cancel: draft.zh.cancel },
    en: { wake: draft.en.wake, finish: draft.en.finish, cancel: draft.en.cancel }
  })
  if (ok) {
    emit('close')
    return
  }
  if (store.voicePhrasesErrorField) {
    await focusField(store.voicePhrasesErrorField)
  }
}

async function onReset() {
  if (!canSave.value || !store.voicePhrasesConfig) return
  const lang = showZh.value && !showEn.value ? 'zh' : showEn.value && !showZh.value ? 'en' : undefined
  const ok = await store.resetVoicePhrases(lang)
  if (ok) {
    syncDraftFromStore()
    return
  }
  if (store.voicePhrasesErrorField) {
    await focusField(store.voicePhrasesErrorField)
  }
}

function onCancel() {
  store.clearVoicePhrasesError()
  syncDraftFromStore()
  emit('close')
}

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.preventDefault()
    onCancel()
  }
}

watch(
  () => props.focusTarget,
  (target) => {
    const firstLang = showZh.value ? 'zh' : 'en'
    const field = target === 'commands' ? `${firstLang}.finish` : `${firstLang}.wake`
    void focusField(field)
  },
  { immediate: true }
)
</script>

<template>
  <form
    ref="root"
    data-testid="voice-phrase-editor"
    class="phrase-editor"
    :aria-label="phraseMsg.title"
    @submit.prevent="onSave"
    @keydown="onKeydown"
  >
    <div class="phrase-editor-head">
      <div class="min-w-0">
        <h3 class="text-sm font-semibold text-[var(--ink)]">{{ phraseMsg.title }}</h3>
        <p class="phrase-copy mt-0.5 text-xs text-[var(--muted)]">{{ phraseMsg.hint }}</p>
      </div>
      <button
        type="button"
        class="v-btn v-btn-secondary shrink-0"
        data-testid="voice-phrases-cancel-btn"
        @click="onCancel"
      >
        <X :size="14" aria-hidden="true" />
        {{ phraseMsg.cancelBtn }}
      </button>
    </div>

    <p v-if="store.voicePhrasesLoading" class="text-xs text-[var(--muted)]" role="status">
      {{ phraseMsg.loading }}
    </p>

    <div
      v-if="bannerErrorText"
      data-testid="voice-phrases-error"
      class="phrase-editor-error"
      role="alert"
    >
      <p class="phrase-copy min-w-0 flex-1 text-xs">{{ bannerErrorText }}</p>
      <button
        v-if="store.voicePhrasesSupported && (store.voicePhrasesLoadFailed || store.voicePhrasesError === 'failed')"
        type="button"
        class="v-btn v-btn-secondary shrink-0"
        data-testid="voice-phrases-retry-btn"
        :disabled="isBusy"
        @click="store.retryVoicePhrases()"
      >
        <RotateCcw :size="14" aria-hidden="true" />
        {{ phraseMsg.retryBtn }}
      </button>
    </div>

    <div v-if="showZh" class="phrase-editor-group">
      <h4 class="text-xs font-medium text-[var(--muted)]">{{ phraseMsg.zhSection }}</h4>
      <div class="phrase-editor-grid">
        <div
          v-for="key in (['wake', 'finish', 'cancel'] as const)"
          :key="`zh.${key}`"
          class="phrase-field"
        >
          <label :for="`phrase-zh-${key}`" class="text-xs font-medium text-[var(--ink)]">
            {{ phraseMsg.fields[key] }}
          </label>
          <input
            :id="`phrase-zh-${key}`"
            v-model="draft.zh[key]"
            type="text"
            class="phrase-input"
            :data-testid="`phrase-input-zh.${key}`"
            :disabled="!canSave"
            :aria-invalid="isFieldInvalid(`zh.${key}`) ? 'true' : undefined"
            :aria-describedby="isFieldInvalid(`zh.${key}`) ? `phrase-error-zh-${key}` : undefined"
            :placeholder="key === 'wake' ? phraseMsg.placeholders.zhWake : undefined"
          />
          <p
            v-if="isFieldInvalid(`zh.${key}`)"
            :id="`phrase-error-zh-${key}`"
            :data-testid="`phrase-error-zh.${key}`"
            class="phrase-copy text-xs text-[var(--danger)]"
            role="alert"
          >
            {{ fieldErrorText }}
          </p>
        </div>
      </div>
    </div>

    <div v-if="showEn" class="phrase-editor-group">
      <h4 class="text-xs font-medium text-[var(--muted)]">{{ phraseMsg.enSection }}</h4>
      <div class="phrase-editor-grid">
        <div
          v-for="key in (['wake', 'finish', 'cancel'] as const)"
          :key="`en.${key}`"
          class="phrase-field"
        >
          <label :for="`phrase-en-${key}`" class="text-xs font-medium text-[var(--ink)]">
            {{ phraseMsg.fields[key] }}
          </label>
          <input
            :id="`phrase-en-${key}`"
            v-model="draft.en[key]"
            type="text"
            class="phrase-input"
            :data-testid="`phrase-input-en.${key}`"
            :disabled="!canSave"
            :aria-invalid="isFieldInvalid(`en.${key}`) ? 'true' : undefined"
            :aria-describedby="isFieldInvalid(`en.${key}`) ? `phrase-error-en-${key}` : undefined"
            :placeholder="key === 'wake' ? phraseMsg.placeholders.enWake : undefined"
          />
          <p
            v-if="isFieldInvalid(`en.${key}`)"
            :id="`phrase-error-en-${key}`"
            :data-testid="`phrase-error-en.${key}`"
            class="phrase-copy text-xs text-[var(--danger)]"
            role="alert"
          >
            {{ fieldErrorText }}
          </p>
        </div>
      </div>
    </div>

    <div class="phrase-editor-actions">
      <button
        type="button"
        class="v-btn v-btn-secondary"
        data-testid="voice-phrases-reset-btn"
        :disabled="!canSave || !store.voicePhrasesConfig"
        @click="onReset"
      >
        <RotateCcw :size="14" aria-hidden="true" />
        {{ phraseMsg.resetBtn }}
      </button>
      <button
        type="submit"
        class="v-btn v-btn-primary"
        data-testid="voice-phrases-save-btn"
        :disabled="!canSave"
        @click.prevent="onSave"
      >
        <Save :size="14" aria-hidden="true" />
        {{ store.voicePhrasesSaving ? phraseMsg.savingBtn : phraseMsg.saveBtn }}
      </button>
    </div>
  </form>
</template>

<style scoped>
.phrase-editor {
  display: flex;
  flex-direction: column;
  gap: .75rem;
  min-width: 0;
  padding: .9rem 1rem;
  border: 1px solid var(--accent-line);
  border-radius: .85rem;
  background: var(--paper);
}
.phrase-editor-head {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: .5rem;
}
.phrase-editor-group {
  display: flex;
  flex-direction: column;
  gap: .4rem;
}
.phrase-editor-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 11.5rem), 1fr));
  gap: .6rem;
}
.phrase-field {
  display: flex;
  flex-direction: column;
  gap: .3rem;
  min-width: 0;
}
.phrase-input {
  width: 100%;
  min-height: 2.25rem;
  padding: .35rem .6rem;
  border: 1px solid var(--line-strong);
  border-radius: .55rem;
  background: var(--bg);
  color: var(--ink);
  font-size: var(--text-body);
}
.phrase-input:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: 1px;
}
.phrase-input[aria-invalid="true"] {
  border-color: var(--danger);
}
.phrase-input:disabled {
  opacity: .6;
  cursor: not-allowed;
}
.phrase-editor-error {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: .5rem;
  padding: .6rem .75rem;
  border: 1px solid var(--danger-line);
  border-radius: .65rem;
  background: var(--danger-light);
  color: var(--danger);
}
.phrase-editor-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: .5rem;
  padding-top: .35rem;
  border-top: 1px solid var(--line);
}
.phrase-copy {
  overflow-wrap: anywhere;
  word-break: break-word;
  line-height: 1.5;
}
</style>
