<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { X, RefreshCw, Power, ShieldCheck, Play } from 'lucide-vue-next'
import StatusIndicator from './StatusIndicator.vue'
import { useModelsStore } from '@/stores/models'
import { usePreferenceStore } from '@/stores/preferences'
import { useRuntimeStore } from '@/stores/runtime'
import { isStreamingAsrModel, ZIPFORMER_STREAMING_MODEL_ID } from '@/stores/speech'
import { useDialogFocus } from '@/composables/useDialogFocus'

const { t } = useI18n()
const store = useRuntimeStore()
const modelsStore = useModelsStore()
const prefStore = usePreferenceStore()
const confirmForceStop = ref(false)
const unloadError = ref('')

const formattedMemory = computed(() => {
  const bytes = store.snapshot.resources.memoryBytes
  if (bytes === null || bytes === undefined) return t('home.metricUnknown')
  return `${Math.round(bytes / (1024 * 1024))} MB`
})

const listenAddressText = computed(() => {
  if (!store.snapshot.endpoint) return t('serviceDialog.listenAddrNone')
  return store.snapshot.endpoint.replace(/^https?:\/\//, '')
})

const listenSubText = computed(() => {
  if (!store.snapshot.endpoint) return t('serviceDialog.ownershipHintNone')
  return store.snapshot.externalAccess
    ? t('serviceDialog.listenAddrExternal')
    : t('serviceDialog.listenAddrInternalOnly')
})

const ownershipHint = computed(() => {
  if (store.isExternal) return t('serviceDialog.ownershipHintExternal')
  if (store.isManaged) return t('serviceDialog.ownershipHintManaged')
  return t('serviceDialog.ownershipHintNone')
})

const releaseFailed = computed(() => Object.keys(store.lastReleaseResult?.errors ?? {}).length > 0)
const releaseMessage = computed(() => {
  const res = store.lastReleaseResult
  if (!res) return ''
  if (res.released.length === 0) return t('serviceDialog.releaseNone')
  return t('serviceDialog.releaseSuccess', { count: res.released.length })
})

const loadedModels = computed(() =>
  (store.snapshot.models ?? []).filter((m) => {
    const s = (m.state || '').toUpperCase()
    return s === 'READY' || s === 'LOADED'
  })
)

// 打开弹窗时刷新真实目录，供“默认”标识回退判定（目录失败不影响已加载列表本身）。
watch(
  () => store.serviceDialogOpen,
  (open) => {
    unloadError.value = ''
    store.lastReleaseResult = null
    if (open) void modelsStore.refreshCatalog()
  },
  { immediate: true }
)

// 用途按任务类型中文化；流式模型单列为字幕用途。界面不展示内部占用计数，只显示空闲/使用中。
function purposeLabel(model: { id: string; task: string; capabilities?: string[] }): string {
  if (isStreamingAsrModel(model)) return t('serviceDialog.purposeCaption')
  switch ((model.task || '').toLowerCase()) {
    case 'asr':
      return t('serviceDialog.purposeAsr')
    case 'tts':
      return t('serviceDialog.purposeTts')
    case 'llm':
    case 'text':
      return t('serviceDialog.purposeText')
    case 'punctuation':
      return t('serviceDialog.purposePunctuation')
    case 'kws':
      return t('serviceDialog.purposeWake')
    case 'vad':
      return t('serviceDialog.purposeVad')
    case 'embedding':
      return t('serviceDialog.purposeEmbedding')
    default:
      return model.task || '—'
  }
}

function preferredModelIdFor(model: { id: string; task: string; capabilities?: string[] }): string {
  const audio = prefStore.preferences.audio
  if (isStreamingAsrModel(model)) return audio.captionModel || ZIPFORMER_STREAMING_MODEL_ID
  switch ((model.task || '').toLowerCase()) {
    case 'asr':
      return audio.asrModel || store.snapshot.capabilities.asr.modelId || ''
    case 'tts':
      return audio.ttsModel ?? ''
    case 'llm':
    case 'text':
      return store.snapshot.ownership === 'external' ? '' : audio.llmModel || store.snapshot.capabilities.text.modelId || ''
    default:
      return ''
  }
}

// 默认判定：该用途已选偏好时仅已选模型为默认；未选（自动）时回退真实目录的默认标识。
function isDefaultLoadedModel(model: { id: string; task: string }): boolean {
  const preferred = preferredModelIdFor(model)
  if (preferred) return preferred === model.id
  return Boolean(modelsStore.models.find((item) => item.id === model.id)?.defaultForAbility)
}

function isModelInUse(model: { refCount: number }): boolean {
  return model.refCount > 0
}

async function handleUnloadModel(id: string) {
  unloadError.value = ''
  store.lastReleaseResult = null
  const ok = await modelsStore.unloadModel(id)
  if (!ok) {
    unloadError.value = modelsStore.actionError?.message || t('serviceDialog.releaseFailed')
  }
  await store.refreshSnapshot()
}

async function handleToggleKeepResident() {
  await store.setKeepModelsResident(!store.snapshot.keepModelsResident)
}

const dialogRef = ref<HTMLElement | null>(null)
const { focusInitial } = useDialogFocus(dialogRef, computed(() => store.serviceDialogOpen), {
  onEscape: () => {
    confirmForceStop.value = false
    store.closeServiceDialog()
  },
  initialFocusSelector: () =>
    confirmForceStop.value
      ? '[data-testid="cancel-force-stop-btn"]'
      : '[data-testid="service-dialog-close-btn"]'
})

watch(confirmForceStop, (confirming) => {
  if (confirming) {
    void nextTick(() => focusInitial())
  }
})

async function handleStopClick() {
  if (store.snapshot.resources.activeTasks > 0 && !confirmForceStop.value) {
    confirmForceStop.value = true
    return
  }
  await store.stopManaged(confirmForceStop.value)
  confirmForceStop.value = false
}

</script>

<template>
  <div
    v-if="store.serviceDialogOpen"
    ref="dialogRef"
    class="fixed inset-0 z-50 flex items-center justify-center bg-[#17252E]/35 p-4"
    role="dialog"
    aria-modal="true"
    :aria-label="t('serviceDialog.title')"
    @click.self="store.closeServiceDialog()"
  >
    <div class="v-card w-full max-w-[540px] p-6 shadow-xl">
      <div class="window-drag flex items-start justify-between gap-4">
        <div>
          <h2 class="text-lg font-bold text-[var(--ink)]">{{ t('serviceDialog.title') }}</h2>
          <p class="mt-0.5 text-xs text-[var(--muted)]">{{ t('serviceDialog.subtitle') }}</p>
        </div>
        <div class="flex items-center gap-2">
          <StatusIndicator :status="store.snapshot.connState" />
          <button
            type="button"
            data-testid="service-dialog-close-btn"
            class="rounded-md p-1 text-[var(--muted)] hover:bg-[var(--bg)] hover:text-[var(--ink)] cursor-pointer"
            :aria-label="t('serviceDialog.close')"
            @click="store.closeServiceDialog()"
          >
            <X class="h-4 w-4" aria-hidden="true" />
          </button>
        </div>
      </div>

      <div class="mt-5 grid grid-cols-3 gap-3">
        <div class="rounded-[9px] border border-[var(--line)] p-3">
          <div class="text-xs text-[var(--muted)]">{{ t('serviceDialog.metricMemory') }}</div>
          <div class="mt-1 text-lg font-bold tabular-nums text-[var(--ink)]">{{ formattedMemory }}</div>
        </div>
        <div class="rounded-[9px] border border-[var(--line)] p-3">
          <div class="text-xs text-[var(--muted)]">{{ t('serviceDialog.metricLoadedModels') }}</div>
          <div class="mt-1 text-lg font-bold tabular-nums text-[var(--ink)]">{{ store.snapshot.resources.loadedModels }}</div>
        </div>
        <div class="rounded-[9px] border border-[var(--line)] p-3">
          <div class="text-xs text-[var(--muted)]">{{ t('serviceDialog.metricActiveTasks') }}</div>
          <div class="mt-1 text-lg font-bold tabular-nums text-[var(--ink)]">{{ store.snapshot.resources.activeTasks }}</div>
        </div>
      </div>

      <div class="mt-4 divide-y divide-[var(--line)] border-t border-b border-[var(--line)] text-xs">
        <div class="flex items-center justify-between gap-4 py-3">
          <div>
            <div class="font-semibold text-[var(--ink)]">{{ t('serviceDialog.listenAddr') }}</div>
            <div class="mt-0.5 text-[var(--muted)]">{{ listenSubText }}</div>
          </div>
          <div class="font-mono text-xs text-[var(--ink)]">{{ listenAddressText }}</div>
        </div>
        <div class="flex items-center justify-between gap-4 py-3">
          <div>
            <div class="font-semibold text-[var(--ink)]">{{ t('serviceDialog.ownershipLabel') }}</div>
            <div class="mt-0.5 text-[var(--muted)]">{{ ownershipHint }}</div>
          </div>
          <span class="rounded-md border border-[var(--line)] bg-[var(--bg)] px-2 py-1 font-medium text-[var(--ink)]">
            {{ t('ownership.' + store.snapshot.ownership) }}
          </span>
        </div>
        <div class="flex items-center justify-between gap-4 py-3">
          <div>
            <div class="font-semibold text-[var(--ink)]">{{ t('serviceDialog.idleUnloadLabel') }}</div>
            <div class="mt-0.5 text-[var(--muted)]">
              {{
                store.snapshot.keepModelsResident
                  ? t('serviceDialog.idlePolicyResident')
                  : t('serviceDialog.idlePolicyDefault')
              }}
            </div>
          </div>
          <button
            type="button"
            class="v-btn v-btn-secondary !py-1 !px-2.5 !text-xs shrink-0"
            :disabled="store.busy || store.isExternal"
            data-testid="dialog-keep-resident-toggle"
            @click="handleToggleKeepResident"
          >
            {{
              store.snapshot.keepModelsResident
                ? t('serviceDialog.keepResidentBtnOn')
                : t('serviceDialog.keepResidentBtnOff')
            }}
          </button>
        </div>
      </div>

      <!-- 已加载模型列表：用途、空闲/使用中与默认标识（不展示内部占用计数） -->
      <div
        class="mt-4 rounded-lg border border-[var(--line)] bg-[var(--bg)]/50 p-3 text-xs"
        data-testid="loaded-models-section"
      >
        <div class="mb-2 flex items-center justify-between">
          <span class="font-semibold text-[var(--ink)]">{{ t('serviceDialog.loadedModelsTitle') }}</span>
          <span class="tabular-nums text-[var(--muted)]">{{ loadedModels.length }}</span>
        </div>
        <div v-if="loadedModels.length === 0" class="py-1 text-[var(--muted)]">
          {{ t('serviceDialog.loadedModelsEmpty') }}
        </div>
        <ul v-else class="max-h-36 space-y-1.5 overflow-y-auto">
          <li
            v-for="m in loadedModels"
            :key="m.id"
            class="flex items-center justify-between gap-2 rounded-md border border-[var(--line)] bg-[var(--paper)] px-2.5 py-1.5"
          >
            <div class="flex min-w-0 flex-wrap items-center gap-2">
              <span class="h-1.5 w-1.5 shrink-0 rounded-full bg-[var(--green)]" aria-hidden="true" />
              <span class="truncate font-mono font-medium text-[var(--ink)]">{{ m.id }}</span>
              <span
                class="shrink-0 rounded bg-[var(--bg)] px-1.5 py-0.5 text-xs text-[var(--muted)]"
                :data-testid="`dialog-model-purpose-${m.id}`"
              >
                {{ purposeLabel(m) }}
              </span>
              <span
                class="shrink-0 rounded px-1.5 py-0.5 text-xs font-medium"
                :class="
                  isModelInUse(m)
                    ? 'bg-[var(--accent-light)] text-[var(--accent)]'
                    : 'bg-[var(--bg)] text-[var(--muted)]'
                "
                :data-testid="`dialog-model-state-${m.id}`"
              >
                {{ m.task === 'kws' ? t('serviceDialog.wakeListening') : isModelInUse(m) ? t('serviceDialog.modelInUse') : t('serviceDialog.modelIdle') }}
              </span>
              <span
                v-if="isDefaultLoadedModel(m)"
                class="shrink-0 rounded bg-[var(--accent)] px-1.5 py-0.5 text-xs font-medium text-[var(--on-accent)]"
                :data-testid="`dialog-model-default-${m.id}`"
              >
                {{ t('serviceDialog.modelDefault') }}
              </span>
            </div>
            <button
              type="button"
              class="v-btn v-btn-secondary !py-0.5 !px-2 !text-xs shrink-0"
              v-if="m.task !== 'kws'"
              :disabled="modelsStore.isModelBusy(m.id) || isModelInUse(m)"
              :title="isModelInUse(m) ? t('serviceDialog.unloadInUseHint') : undefined"
              :data-testid="`dialog-unload-model-${m.id}`"
              @click="handleUnloadModel(m.id)"
            >
              {{ t('serviceDialog.unloadModelBtn') }}
            </button>
          </li>
        </ul>
      </div>

      <div class="mt-4 flex items-center gap-2 rounded-lg border border-[var(--line)] bg-[var(--bg)] px-3 py-2.5 text-xs text-[var(--muted)]">
        <ShieldCheck class="h-4 w-4 shrink-0 text-[var(--accent)]" aria-hidden="true" />
        <span>{{ t('serviceDialog.safetyNotice') }}</span>
      </div>

      <div v-if="unloadError || store.actionError || releaseFailed" role="alert" class="mt-3 rounded-lg border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2 text-xs text-[var(--danger)]">
        {{ unloadError || store.actionError?.message || t('serviceDialog.releaseFailed') }}
      </div>

      <div v-else-if="releaseMessage" class="mt-3 rounded-lg border border-[var(--line)] bg-[var(--green-light)] px-3 py-2 text-xs text-[var(--green)]">
        {{ releaseMessage }}
      </div>

      <div v-if="confirmForceStop" class="mt-3 rounded-lg border border-[var(--warn-line)] bg-[var(--warn-light)] px-3 py-2 text-xs text-[var(--warn)]">
        {{ t('serviceDialog.confirmStopHint', { count: store.snapshot.resources.activeTasks }) }}
      </div>

      <div class="mt-5 flex flex-wrap items-center justify-end gap-2">
        <button
          type="button"
          class="v-btn v-btn-secondary"
          :disabled="store.busy || !store.isConnected"
          @click="unloadError = ''; store.releaseIdleModels()"
        >
          <RefreshCw class="h-3.5 w-3.5" aria-hidden="true" />
          <span>{{ t('serviceDialog.releaseIdleBtn') }}</span>
        </button>

        <button
          v-if="!store.isConnected"
          type="button"
          class="v-btn v-btn-primary"
          :disabled="store.busy"
          @click="store.startManaged(false)"
        >
          <Play class="h-3.5 w-3.5" aria-hidden="true" />
          <span>{{ t('serviceDialog.startBtn') }}</span>
        </button>

        <button
          v-if="store.isConnected"
          type="button"
          class="v-btn v-btn-secondary"
          :disabled="store.busy || store.isExternal"
          :title="store.isExternal ? t('serviceDialog.ownershipHintExternal') : undefined"
          @click="store.restartManaged()"
        >
          <RefreshCw class="h-3.5 w-3.5" aria-hidden="true" />
          <span>{{ t('serviceDialog.restartBtn') }}</span>
        </button>

        <button
          v-if="confirmForceStop"
          type="button"
          class="v-btn v-btn-secondary"
          data-testid="cancel-force-stop-btn"
          @click="confirmForceStop = false"
        >
          {{ t('serviceDialog.cancelBtn') }}
        </button>

        <button
          v-if="store.isConnected"
          type="button"
          class="v-btn v-btn-danger"
          :disabled="store.busy || store.isExternal"
          :title="store.isExternal ? t('serviceDialog.ownershipHintExternal') : undefined"
          @click="handleStopClick"
        >
          <Power class="h-3.5 w-3.5" aria-hidden="true" />
          <span>{{ confirmForceStop ? t('serviceDialog.forceStopBtn') : t('serviceDialog.stopBtn') }}</span>
        </button>
      </div>
    </div>
  </div>
</template>
