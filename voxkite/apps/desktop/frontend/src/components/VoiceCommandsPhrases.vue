<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Pencil } from 'lucide-vue-next'
import { dictationMessages } from '@/locales/dictation'
import { useDictationStore } from '@/stores/dictation'
import type { VoiceCommands } from '@/types/dictation'

const props = defineProps<{ language: VoiceCommands }>()
const emit = defineEmits<{ 'edit-phrases': [target: 'commands'] }>()

const { locale } = useI18n()
const store = useDictationStore()
const msg = computed(() =>
  locale.value.startsWith('en') ? dictationMessages.en : dictationMessages['zh-CN']
)

const zhCommands = computed(() => [
  { key: 'end' as const, phrase: store.voicePhrasesConfig?.current.zh.finish || '结束输入' },
  { key: 'cancel' as const, phrase: store.voicePhrasesConfig?.current.zh.cancel || '取消输入' }
])

const enCommands = computed(() => [
  { key: 'end' as const, phrase: store.voicePhrasesConfig?.current.en.finish || 'Finish dictation' },
  { key: 'cancel' as const, phrase: store.voicePhrasesConfig?.current.en.cancel || 'Cancel dictation' }
])

const showEnAlternateEnd = computed(() => {
  const current = (store.voicePhrasesConfig?.current.en.finish || 'Finish dictation').trim().toLowerCase()
  const def = (store.voicePhrasesConfig?.defaults.en.finish || 'Finish dictation').trim().toLowerCase()
  return current === def
})

const showZh = computed(() => props.language === 'zh' || props.language === 'zh-en')
const showEn = computed(() => props.language === 'en' || props.language === 'zh-en')

function description(key: 'end' | 'cancel') {
  return key === 'end' ? msg.value.voiceCommands.endDesc : msg.value.voiceCommands.cancelDesc
}
</script>

<template>
  <div v-if="props.language !== 'off'" data-testid="voice-commands-phrases" class="phrase-area">
    <div class="phrase-head">
      <h3 class="text-sm font-semibold text-[var(--ink)]">{{ msg.voiceCommands.commandsTitle }}</h3>
      <button
        type="button"
        class="phrase-edit-btn"
        data-testid="voice-phrases-edit-btn"
        @click="emit('edit-phrases', 'commands')"
      >
        <Pencil :size="13" aria-hidden="true" />
        {{ msg.voiceCommands.customPhrases.editBtn }}
      </button>
    </div>
    <div class="phrase-groups">
      <section v-if="showZh" data-testid="voice-commands-phrases-zh" class="phrase-group" :aria-label="msg.voiceCommands.zhGroup">
        <h4 class="mb-2 text-xs font-medium text-[var(--muted)]">{{ msg.voiceCommands.zhGroup }}</h4>
        <div class="phrase-list">
          <div v-for="cmd in zhCommands" :key="cmd.key" :data-testid="'voice-command-zh-' + cmd.key" class="phrase-card">
            <span lang="zh-CN" class="phrase-text">{{ cmd.phrase }}</span>
            <p class="phrase-desc">{{ description(cmd.key) }}</p>
          </div>
        </div>
      </section>
      <section v-if="showEn" data-testid="voice-commands-phrases-en" class="phrase-group" :aria-label="msg.voiceCommands.enGroup">
        <h4 class="mb-2 text-xs font-medium text-[var(--muted)]">{{ msg.voiceCommands.enGroup }}</h4>
        <div class="phrase-list">
          <div v-for="cmd in enCommands" :key="cmd.key" :data-testid="'voice-command-en-' + cmd.key" class="phrase-card">
            <span lang="en" class="phrase-text">{{ cmd.phrase }}</span>
            <p v-if="cmd.key === 'end' && showEnAlternateEnd" class="phrase-desc">{{ msg.voiceCommands.alternateEnd }} <span lang="en">Stop dictation</span></p>
            <p class="phrase-desc">{{ description(cmd.key) }}</p>
          </div>
        </div>
      </section>
    </div>
  </div>
</template>

<style scoped>
.phrase-area { display: flex; flex-direction: column; gap: .75rem; min-width: 0; }
.phrase-head { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: .5rem; }
.phrase-edit-btn {
  display: inline-flex; align-items: center; gap: .3rem;
  padding: .2rem .55rem; border-radius: .5rem;
  color: var(--accent); font-size: .75rem; font-weight: 500; cursor: pointer;
}
.phrase-edit-btn:hover { background: var(--accent-light); }
.phrase-edit-btn:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.phrase-groups { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 16rem), 1fr)); gap: .75rem; min-width: 0; }
.phrase-group { min-width: 0; }
.phrase-list { display: grid; gap: .5rem; min-width: 0; }
.phrase-card {
  display: flex; flex-direction: column; gap: .35rem; min-width: 0;
  padding: .85rem 1rem; border: 1px solid var(--line); border-radius: .75rem;
  background: var(--paper);
}
.phrase-text {
  font-size: var(--text-body); font-weight: 600; color: var(--ink);
  overflow-wrap: anywhere; word-break: break-word;
}
.phrase-desc {
  font-size: var(--text-aux); line-height: 1.5; color: var(--muted);
  overflow-wrap: anywhere; word-break: break-word;
}
</style>
