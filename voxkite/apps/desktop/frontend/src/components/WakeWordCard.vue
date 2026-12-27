<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { AudioLines, Download, LoaderCircle, Pencil, RotateCcw, X } from 'lucide-vue-next'
import { dictationMessages } from '@/locales/dictation'
import { useDictationStore } from '@/stores/dictation'

const emit = defineEmits<{ 'edit-phrases': [target: 'wake'] }>()

const { locale } = useI18n()
const store = useDictationStore()

const msg = computed(() =>
  locale.value.startsWith('en') ? dictationMessages.en : dictationMessages['zh-CN']
)
const wakeMsg = computed(() => msg.value.voiceCommands.wake)

// 总开关开启时按当前生效语言展示；关闭时按记忆的语言提前展示可用唤醒短语
const displayLanguage = computed(() =>
  store.voiceCommandsEnabled ? store.voiceCommands : store.voiceCommandLanguage
)
const zhWakePhrase = computed(
  () => store.voicePhrasesConfig?.current.zh.wake || store.wakeStatus?.zhPhrase || ''
)
const enWakePhrase = computed(
  () => store.voicePhrasesConfig?.current.en.wake || store.wakeStatus?.enPhrase || ''
)
const showZhPhrase = computed(
  () =>
    (displayLanguage.value === 'zh' || displayLanguage.value === 'zh-en') &&
    Boolean(zhWakePhrase.value)
)
const showEnPhrase = computed(
  () =>
    (displayLanguage.value === 'en' || displayLanguage.value === 'zh-en') &&
    Boolean(enWakePhrase.value)
)
const hasPhrases = computed(() => showZhPhrase.value || showEnPhrase.value)

const statusBadgeText = computed(() => {
  if (!store.wakeSupported) return wakeMsg.value.statusUnsupported
  if (store.wakeLoadFailed && !store.wakeStatus) return wakeMsg.value.statusUnknown
  if (!store.wakeStatus) return wakeMsg.value.statusUnknown
  return wakeMsg.value.phases[store.wakeStatus.phase]
})

const statusBadgeTone = computed(() => {
  if (!store.wakeSupported || store.wakeLoadFailed) return 'danger'
  switch (store.wakePhase) {
    case 'listening':
      return 'ok'
    case 'starting':
    case 'installing':
      return 'accent'
    case 'paused':
      return 'warn'
    case 'error':
      return 'danger'
    default:
      return 'neutral'
  }
})

const reasonText = computed(() => {
  const reason = store.wakeReason
  if (!reason) return ''
  return wakeMsg.value.reasons[reason] ?? ''
})

const switchDisabled = computed(() => {
  if (!store.wakeSupported) return true
  if (store.wakeLoading || store.wakeActionBusy) return true
  if (store.wakeLoadFailed && !store.wakeStatus) return true
  if (store.wakePhase === 'installing') return true
  if (store.voiceCommandsLoading || store.voiceCommandsSaving || store.voiceCommandsLoadFailed) {
    return true
  }
  // 已经处于开启态时允许用户关闭；从未开启态打开则必须满足总开关已开且模型已安装
  if (!store.wakeEnabled) {
    if (!store.voiceCommandsEnabled) return true
    if (!store.wakeInstalled) return true
  }
  return false
})

const disableBeforeRepair = computed(() => store.wakeEnabled && !store.wakeInstalled && store.wakePhase !== 'installing')

const showInstallAction = computed(
  () =>
    store.wakeSupported &&
    store.wakeStatus !== null &&
    !store.wakeEnabled &&
    !store.wakeInstalled &&
    store.wakePhase !== 'installing'
)

const showInstallingState = computed(
  () => store.wakeSupported && store.wakePhase === 'installing'
)

const alertText = computed(() => {
  if (!store.wakeSupported || store.wakeError === 'unsupported') {
    return wakeMsg.value.unsupported
  }
  if (store.wakeLoadFailed) {
    return store.wakeErrorDetail
      ? `${wakeMsg.value.loadFailed} (${wakeMsg.value.detailLabel}: ${store.wakeErrorDetail})`
      : wakeMsg.value.loadFailed
  }
  if (disableBeforeRepair.value) return wakeMsg.value.disableBeforeRepair
  if (store.wakePhase === 'error') {
    return reasonText.value || wakeMsg.value.actionFailed
  }
  if (store.wakeError === 'failed') {
    return store.wakeErrorDetail
      ? `${wakeMsg.value.actionFailed} (${wakeMsg.value.detailLabel}: ${store.wakeErrorDetail})`
      : wakeMsg.value.actionFailed
  }
  return ''
})

const showRetry = computed(
  () =>
    store.wakeSupported &&
    (store.wakeLoadFailed || store.wakeError === 'failed' || store.wakePhase === 'error') &&
    store.wakePhase !== 'installing'
)

function onToggleWake(event: Event) {
  const target = event.target as HTMLInputElement
  if (switchDisabled.value) {
    target.checked = store.wakeEnabled
    return
  }
  const desired = target.checked
  void store.setWakeEnabled(desired).then((ok) => {
    if (!ok) {
      target.checked = store.wakeEnabled
    }
  })
}

onMounted(() => {
  store.subscribeWakeEvents()
  void store.loadWakeStatus()
})

onBeforeUnmount(() => {
  store.unsubscribeWakeEvents()
})
</script>

<template>
  <section
    data-testid="wake-word-card"
    class="wake-card"
    :aria-label="wakeMsg.title"
  >
    <div class="wake-head">
      <div class="wake-title-wrap">
        <span class="wake-icon" aria-hidden="true">
          <AudioLines :size="16" />
        </span>
        <div class="min-w-0">
          <div class="wake-title-row">
            <label for="wake-word-switch" class="text-sm font-semibold text-[var(--ink)]">
              {{ wakeMsg.title }}
            </label>
            <span
              data-testid="wake-status-badge"
              class="wake-badge"
              :class="`wake-badge-${statusBadgeTone}`"
              role="status"
            >
              {{ statusBadgeText }}
            </span>
          </div>
          <p class="wake-copy mt-1 text-xs text-[var(--muted)]">{{ wakeMsg.switchDesc }}</p>
        </div>
      </div>

      <input
        id="wake-word-switch"
        type="checkbox"
        class="v-switch shrink-0"
        data-testid="wake-word-switch"
        :checked="store.wakeEnabled"
        :disabled="switchDisabled"
        :aria-label="wakeMsg.switchLabel"
        @change="onToggleWake"
      />
    </div>

    <div v-if="hasPhrases" data-testid="wake-word-phrases" class="wake-phrases">
      <div class="wake-phrases-head">
        <span class="text-xs font-medium text-[var(--muted)]">{{ wakeMsg.phrasesLabel }}</span>
        <button
          type="button"
          class="wake-edit-link"
          data-testid="wake-edit-phrases-btn"
          @click="emit('edit-phrases', 'wake')"
        >
          <Pencil :size="12" aria-hidden="true" />
          {{ wakeMsg.editBtn }}
        </button>
      </div>
      <div class="wake-phrase-list">
        <span v-if="showZhPhrase" class="wake-phrase-chip" lang="zh-CN">
          <span class="wake-phrase-lang">{{ wakeMsg.zhTag }}</span>
          <span class="wake-phrase-text">{{ zhWakePhrase }}</span>
        </span>
        <span v-if="showEnPhrase" class="wake-phrase-chip" lang="en">
          <span class="wake-phrase-lang">{{ wakeMsg.enTag }}</span>
          <span class="wake-phrase-text">{{ enWakePhrase }}</span>
        </span>
      </div>
    </div>

    <p
      v-if="store.wakePhase === 'paused' && reasonText"
      data-testid="wake-reason-text"
      class="wake-notice wake-notice-warn wake-copy text-xs"
      role="status"
    >
      {{ reasonText }}
    </p>

    <p
      v-if="!store.voiceCommandsLoading && !store.voiceCommandsLoadFailed && !store.voiceCommandsEnabled"
      data-testid="wake-requires-commands"
      class="wake-notice wake-notice-info wake-copy text-xs"
    >
      {{ wakeMsg.requiresCommands }}
    </p>

    <div v-if="showInstallAction" class="wake-model-row">
      <p class="wake-copy min-w-0 flex-1 text-xs text-[var(--muted)]">{{ wakeMsg.modelMissing }}</p>
      <button
        type="button"
        class="v-btn v-btn-secondary shrink-0"
        data-testid="wake-install-btn"
        :disabled="store.wakeActionBusy"
        @click="store.installWakeModel()"
      >
        <Download :size="15" aria-hidden="true" />
        {{ wakeMsg.installBtn }}
      </button>
    </div>

    <div v-if="showInstallingState" data-testid="wake-installing" class="wake-model-row" role="status">
      <p class="wake-copy flex min-w-0 flex-1 items-center gap-2 text-xs text-[var(--accent)]">
        <LoaderCircle :size="15" class="wake-spin shrink-0" aria-hidden="true" />
        <span>{{ wakeMsg.modelInstalling }}</span>
      </p>
      <button
        type="button"
        class="v-btn v-btn-secondary shrink-0"
        data-testid="wake-cancel-install-btn"
        :disabled="store.wakeActionBusy"
        @click="store.cancelWakeInstall()"
      >
        <X :size="15" aria-hidden="true" />
        {{ wakeMsg.cancelInstallBtn }}
      </button>
    </div>

    <div v-if="alertText" data-testid="wake-error" class="wake-error" role="alert">
      <p class="wake-copy min-w-0 flex-1 text-xs">{{ alertText }}</p>
      <button
        v-if="showRetry && !disableBeforeRepair"
        type="button"
        class="v-btn v-btn-secondary shrink-0"
        data-testid="wake-retry-btn"
        :disabled="store.wakeActionBusy"
        @click="store.retryWakeAction()"
      >
        <RotateCcw :size="15" aria-hidden="true" />
        {{ wakeMsg.retryBtn }}
      </button>
    </div>

    <div data-testid="wake-word-notes" class="wake-notes">
      <h3 class="text-xs font-semibold text-[var(--ink)]">{{ wakeMsg.notesTitle }}</h3>
      <ul class="wake-copy mt-1.5 list-disc space-y-1 pl-4 text-xs text-[var(--muted)]">
        <li v-for="(note, idx) in wakeMsg.notes" :key="idx">{{ note }}</li>
      </ul>
    </div>
  </section>
</template>

<style scoped>
.wake-card {
  display: flex;
  flex-direction: column;
  gap: .75rem;
  min-width: 0;
  padding: 1rem;
  border: 1px solid var(--accent-line);
  border-radius: .85rem;
  background: var(--surface);
}
.wake-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 1rem;
}
.wake-title-wrap {
  display: flex;
  align-items: flex-start;
  gap: .65rem;
  min-width: 0;
}
.wake-icon {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 2rem;
  height: 2rem;
  flex-shrink: 0;
  border-radius: .6rem;
  background: var(--accent-light);
  color: var(--accent);
}
.wake-title-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: .5rem;
}
.wake-badge {
  display: inline-flex;
  align-items: center;
  padding: .1rem .45rem;
  border-radius: 999px;
  font-size: .7rem;
  font-weight: 600;
  line-height: 1.4;
  border: 1px solid transparent;
}
.wake-badge-neutral { background: var(--well); color: var(--muted); }
.wake-badge-accent { background: var(--accent-light); color: var(--accent); border-color: var(--accent-line); }
.wake-badge-ok { background: var(--green-light); color: var(--green); border-color: var(--green-line); }
.wake-badge-warn { background: var(--warn-light); color: var(--warn); border-color: var(--warn-line); }
.wake-badge-danger { background: var(--danger-light); color: var(--danger); border-color: var(--danger-line); }
.wake-phrases {
  display: flex;
  flex-direction: column;
  gap: .4rem;
  padding-top: .5rem;
  border-top: 1px solid var(--line);
}
.wake-phrases-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: .5rem;
}
.wake-edit-link {
  display: inline-flex;
  align-items: center;
  gap: .25rem;
  padding: .15rem .45rem;
  border-radius: .45rem;
  color: var(--accent);
  font-size: .75rem;
  font-weight: 500;
  cursor: pointer;
}
.wake-edit-link:hover { background: var(--accent-light); }
.wake-edit-link:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.wake-phrase-list {
  display: flex;
  flex-wrap: wrap;
  gap: .5rem;
}
.wake-phrase-chip {
  display: inline-flex;
  align-items: center;
  gap: .4rem;
  padding: .3rem .65rem;
  border: 1px solid var(--line-strong);
  border-radius: .6rem;
  background: var(--paper);
}
.wake-phrase-lang {
  font-size: .7rem;
  color: var(--muted);
}
.wake-phrase-text {
  font-size: .875rem;
  font-weight: 600;
  color: var(--ink);
  overflow-wrap: anywhere;
}
.wake-model-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: .75rem;
  padding: .65rem .75rem;
  border: 1px solid var(--line);
  border-radius: .7rem;
  background: var(--paper);
}
.wake-notice {
  padding: .6rem .75rem;
  border-radius: .65rem;
  border: 1px solid transparent;
}
.wake-notice-info {
  background: var(--accent-light);
  border-color: var(--accent-line);
  color: var(--ink);
}
.wake-notice-warn {
  background: var(--warn-light);
  border-color: var(--warn-line);
  color: var(--warn);
}
.wake-error {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: .5rem;
  padding: .65rem .75rem;
  border: 1px solid var(--danger-line);
  border-radius: .7rem;
  background: var(--danger-light);
  color: var(--danger);
}
.wake-notes {
  padding-top: .5rem;
  border-top: 1px solid var(--line);
}
.wake-copy {
  overflow-wrap: anywhere;
  word-break: break-word;
  line-height: 1.55;
}
.wake-spin {
  animation: wake-rotate 1s linear infinite;
}
@keyframes wake-rotate {
  from { transform: rotate(0deg); }
  to { transform: rotate(360deg); }
}
@container (max-width: 40rem) {
  .wake-card { padding: .85rem; }
}
</style>
