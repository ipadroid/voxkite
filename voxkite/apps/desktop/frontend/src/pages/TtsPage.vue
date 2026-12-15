<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import {
  AlertTriangle,
  Box,
  Loader2,
  Play,
  RefreshCw,
    AudioLines,
  Trash2,
  Volume2
} from 'lucide-vue-next'
import AudioPlayer from '@/components/AudioPlayer.vue'
import PageHeader from '@/components/PageHeader.vue'
import StatusIndicator from '@/components/StatusIndicator.vue'
import { ttsMessages } from '@/locales/tts'
import { useModelsStore } from '@/stores/models'
import { useRuntimeStore } from '@/stores/runtime'
import { MAX_TTS_TEXT_BYTES, useSynthesisStore } from '@/stores/synthesis'
import { useSelectionTtsStore } from '@/stores/selectionTts'
import type { TTSVoiceInfo } from '@/types/synthesis'

const { locale } = useI18n()
const router = useRouter()
const runtimeStore = useRuntimeStore()
const modelsStore = useModelsStore()
const synthStore = useSynthesisStore()
const selectionTtsStore = useSelectionTtsStore()

const msg = computed(() => (locale.value.startsWith('en') ? ttsMessages.en : ttsMessages['zh-CN']))

// 划词卡片双语文案：页内点击必然落在自身窗口且被拒，故只引导托盘入口（不提供页内朗读按钮）。
const selTexts = computed(() =>
  locale.value.startsWith('en')
    ? {
        title: 'Read selected text',
        desc: 'Requires Accessibility permission. Passwords and protected fields are excluded. The clipboard stays untouched.',
        trayGuidance:
          'Select text in another app, then choose 朗读选中文本 (Read selected text) from the Voxkite tray menu.',
        stop: 'Stop reading',
        speakingPrefix: 'Reading: ',
        stoppedPrefix: 'Stopped: ',
        fallbackPreview: 'Selected text',
        sourcePrefix: 'Source: '
      }
    : {
        title: '划词朗读',
        desc: '需开启辅助功能权限。不会读取密码框或受保护字段，也不会使用剪贴板。',
        trayGuidance:
          '在其他应用中选中文字，点击菜单栏的 Voxkite 图标，在托盘菜单中选择「朗读选中文本」。',
        stop: '停止朗读',
        speakingPrefix: '正在朗读：',
        stoppedPrefix: '已停止：',
        fallbackPreview: '选区文本',
        sourcePrefix: '来源：'
      }
)

onMounted(() => {
  synthStore.ensureSubscribed()
  selectionTtsStore.subscribeEvents()
  void synthStore.refreshVoices()
  void synthStore.refreshOutputDevices()
  void selectionTtsStore.refreshState()
})

onBeforeUnmount(() => {
  selectionTtsStore.disposeSubscription()
})

function languageLabel(lang: string): string {
  return msg.value.languageNames[lang] ?? lang
}

function handlePreviewVoice(voice: TTSVoiceInfo) {
  const sample = voice.language.startsWith('en')
    ? msg.value.previewSampleEn
    : msg.value.previewSampleZh
  void synthStore.previewVoice(voice, sample)
}

function genderLabel(gender: string): string {
  if (gender === 'female') return msg.value.femaleLabel
  if (gender === 'male') return msg.value.maleLabel
  return ''
}

const quickVoices = computed(() =>
  synthStore.voices.filter((voice) => !synthStore.selectedModelId || voice.modelId === synthStore.selectedModelId)
)

function voiceDisplayName(voice: TTSVoiceInfo): string {
  const rawName = (voice.name || '').trim()
  const baseName = rawName.split('(')[0]?.trim() ?? ''
  if (baseName && baseName !== voice.id) return baseName

  const suffixMatch = voice.id.match(/(\d+)$/)
  const suffix = suffixMatch
    ? String(Number(suffixMatch[1])).padStart(2, '0')
    : voice.id.split('_').pop() || voice.id
  const languageGenderSeparator = locale.value.startsWith('en') ? ' ' : ''
  const prefix = [languageLabel(voice.language), genderLabel(voice.gender)]
    .filter(Boolean)
    .join(languageGenderSeparator)
  return prefix ? `${prefix} ${suffix}` : suffix
}

function voiceMetaLabel(voice: TTSVoiceInfo): string {
  const rawName = (voice.name || '').trim()
  const baseName = rawName.split('(')[0]?.trim() ?? ''
  if (baseName && baseName !== voice.id) {
    const language = languageLabel(voice.language)
    return language && language !== baseName ? `${voice.id} · ${language}` : voice.id
  }
  return voice.id
}

function previewAriaLabel(voice: TTSVoiceInfo): string {
  return `${msg.value.previewVoiceBtn}: ${voiceDisplayName(voice)} (${voice.id})`
}

const previewVoiceDisplay = computed(() => {
  const voice = synthStore.voices.find((v) => v.id === synthStore.previewVoiceId)
  return voice ? voiceDisplayName(voice) : synthStore.previewVoiceId
})

const synthesizeButtonLabel = computed(() => {
  if (synthStore.isSynthesizing) return msg.value.synthesizingBtn
  if (synthStore.hasCompletedAudio) return msg.value.regenerateBtn
  return msg.value.synthesizePlayBtn
})

function goModels() {
  void router.push('/models')
}

function isLoadedState(state?: string): boolean {
  const s = (state || '').toUpperCase()
  return s === 'READY' || s === 'LOADED'
}

const selectedTtsModel = computed(() =>
  synthStore.models.find((m) => m.id === synthStore.selectedModelId)
)

const isSelectedModelLoaded = computed(() => {
  const model = selectedTtsModel.value
  if (!model) return false
  if (isLoadedState(model.state)) return true
  const runtimeMatch = (runtimeStore.snapshot.models ?? []).find((m) => m.id === model.id)
  return Boolean(runtimeMatch && isLoadedState(runtimeMatch.state))
})

const loadingSelectedModel = computed(() =>
  Boolean(synthStore.selectedModelId && modelsStore.isModelBusy(synthStore.selectedModelId))
)

const synthesizeDisabledReason = computed(() => {
  if (synthStore.isSynthesizing || synthStore.isPlaying || synthStore.isPreviewing) return ''
  if (!synthStore.installed || !synthStore.selectedModelId) return msg.value.disabledNoModelReason
  if (!synthStore.text.trim()) return msg.value.disabledEmptyReason
  if (!synthStore.selectedVoiceId) return msg.value.disabledNoVoiceReason
  if (synthStore.textByteLength > MAX_TTS_TEXT_BYTES) return msg.value.disabledTooLongReason
  return ''
})

async function handleLoadSelectedModel() {
  const id = synthStore.selectedModelId
  if (!id) return
  const ok = await modelsStore.loadModel(id)
  if (ok) {
    await Promise.all([synthStore.refreshVoices(), runtimeStore.refreshSnapshot()])
  }
}
</script>

<template>
  <div class="space-y-4">
    <PageHeader :title="msg.title" :subtitle="msg.subtitle">
      <template #actions>
        <StatusIndicator v-if="runtimeStore.snapshot.capabilities.tts.status !== 'available'"
          :status="runtimeStore.snapshot.capabilities.tts.status" />
      </template>
    </PageHeader>

    <!-- 未安装本地 TTS 模型引导 -->
    <div
      v-if="!synthStore.loadingVoices && !synthStore.installed"
      class="v-card flex flex-wrap items-center justify-between gap-4 border-[var(--warn-line)] bg-[var(--warn-light)] p-4"
      data-testid="tts-missing-model-banner"
    >
      <div class="flex items-start gap-3">
        <AlertTriangle class="mt-0.5 h-5 w-5 shrink-0 text-[var(--warn)]" aria-hidden="true" />
        <div>
          <div class="text-sm font-semibold text-[var(--ink)]">
            {{ msg.missingModelTitle }}
          </div>
          <p class="mt-0.5 text-xs text-[var(--muted)]">
            {{ synthStore.missingReason || msg.missingModelDesc }}
          </p>
        </div>
      </div>
      <div class="flex items-center gap-2">
        <button
          type="button"
          class="v-btn v-btn-secondary"
          data-testid="refresh-voices-btn"
          @click="synthStore.refreshVoices()"
        >
          <RefreshCw class="h-3.5 w-3.5" aria-hidden="true" />
          <span>{{ msg.refreshBtn }}</span>
        </button>
        <button
          type="button"
          class="v-btn v-btn-primary"
          data-testid="go-models-btn"
          @click="goModels"
        >
          <Box class="h-4 w-4" aria-hidden="true" />
          <span>{{ msg.goToModelsBtn }}</span>
        </button>
      </div>
    </div>

    <!-- 已安装但尚未加载到内存的提示条 -->
    <div
      v-if="!synthStore.loadingVoices && synthStore.installed && selectedTtsModel && !isSelectedModelLoaded"
      class="v-card flex flex-wrap items-center justify-between gap-4 border-[var(--accent-line)] bg-[var(--accent-light)] p-4"
      data-testid="tts-unloaded-model-banner"
    >
      <div class="flex items-start gap-3">
        <Box class="mt-0.5 h-5 w-5 shrink-0 text-[var(--accent)]" aria-hidden="true" />
        <p class="text-xs text-[var(--ink)]">
          {{ msg.unloadedModelDesc.replace('{model}', selectedTtsModel.id) }}
        </p>
      </div>
      <button
        type="button"
        class="v-btn v-btn-primary shrink-0"
        :disabled="loadingSelectedModel"
        data-testid="tts-load-model-btn"
        @click="handleLoadSelectedModel"
      >
        <Loader2 v-if="loadingSelectedModel" class="h-4 w-4 animate-spin" aria-hidden="true" />
        <Play v-else class="h-4 w-4" aria-hidden="true" />
        <span>{{ loadingSelectedModel ? msg.loadingModelBtn : msg.loadNowBtn }}</span>
      </button>
    </div>

    <div class="reader">
      <section class="v-card flex flex-col gap-3 p-4">
        <div class="flex items-center justify-between gap-2">
          <h2 class="text-base font-semibold text-[var(--ink)]">{{ msg.inputTitle }}</h2>
          <button
            type="button"
            class="v-btn v-btn-secondary !py-1 !px-2.5 !text-xs"
            :disabled="!synthStore.text"
            data-testid="tts-clear-btn"
            @click="synthStore.text = ''"
          >
            <Trash2 class="h-3.5 w-3.5" aria-hidden="true" />
            <span>{{ msg.clearBtn }}</span>
          </button>
        </div>

        <textarea
          data-dictation
          v-model="synthStore.text"
          rows="5"
          :aria-label="msg.inputTitle"
          :placeholder="msg.inputPlaceholder"
          class="w-full resize-y rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3 text-sm leading-relaxed text-[var(--ink)] focus:border-[var(--accent)] focus:bg-[var(--paper)] focus:outline-none"
          data-testid="tts-text-input"
        />

        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="space-y-0.5">
            <div class="sr-only">{{ msg.charLimitHint }}</div>
            <div
              class="text-xs tabular-nums"
              :class="
                synthStore.textByteLength > MAX_TTS_TEXT_BYTES
                  ? 'text-[var(--danger)] font-medium'
                  : 'text-[var(--muted)]'
              "
              data-testid="tts-byte-counter"
            >
              {{
                msg.charCount
                  .replace('{count}', String(synthStore.textByteLength))
                  .replace('{max}', String(MAX_TTS_TEXT_BYTES))
              }}
            </div>
          </div>

          <div class="flex flex-col items-end gap-1">
            <button
              type="button"
              class="v-btn v-btn-primary focus-visible:ring-2 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
              :disabled="!synthStore.canSynthesize"
              :title="synthesizeDisabledReason || undefined"
              :aria-describedby="synthesizeDisabledReason ? 'tts-disabled-reason' : undefined"
              data-testid="tts-synthesize-btn"
              @click="synthStore.synthesizeAndPlay()"
            >
              <Loader2
                v-if="synthStore.isSynthesizing"
                class="h-4 w-4 animate-spin"
                aria-hidden="true"
              />
              <Play v-else class="h-4 w-4" aria-hidden="true" />
              <span>{{ synthesizeButtonLabel }}</span>
            </button>
            <span
              v-if="synthesizeDisabledReason"
              :class="{ 'sr-only': !synthStore.text }"
              id="tts-disabled-reason"
              data-testid="tts-disabled-reason"
              class="max-w-full break-words text-right text-xs text-[var(--muted)]"
            >
              {{ synthesizeDisabledReason }}
            </span>
          </div>
        </div>
      </section>
      <aside class="voice-settings space-y-3" data-testid="tts-advanced">
        <div class="flex items-center justify-between">
          <h2 class="text-base font-semibold text-[var(--ink)]">{{ msg.settingsTitle }}</h2>
          <button
            type="button"
            class="v-btn v-btn-secondary !py-1 !px-2 !text-xs"
            :disabled="synthStore.loadingVoices"
            @click="synthStore.refreshVoices()"
          >
            <RefreshCw
              class="h-3 w-3"
              :class="{ 'animate-spin': synthStore.loadingVoices }"
              aria-hidden="true"
            />
            <span>{{ msg.refreshBtn }}</span>
          </button>
        </div>

        <div v-if="synthStore.loadingVoices" class="flex items-center gap-2 text-xs text-[var(--muted)]">
          <Loader2 class="h-4 w-4 animate-spin" aria-hidden="true" />
          <span>{{ msg.loadingVoices }}</span>
        </div>

        <template v-else>
          <div class="voices-toolbar">
          <!-- 模型选择 -->
          <div class="space-y-1.5">
            <label for="tts-model-select" class="block text-xs font-medium text-[var(--muted)]">
              {{ msg.modelLabel }}
            </label>
            <select
              id="tts-model-select"
              v-model="synthStore.selectedModelId"
              :disabled="synthStore.isBusy || synthStore.isPreviewing || !synthStore.installed || synthStore.models.length === 0"
              class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2.5 py-2 text-sm text-[var(--ink)] disabled:bg-[var(--bg)]"
              data-testid="tts-model-select"
            >
              <option v-if="synthStore.models.length === 0" value="">
                {{ msg.missingModelTitle }}
              </option>
              <option v-if="synthStore.models.length && !synthStore.selectedModelId" value="" disabled>{{ locale === 'en' ? 'Default unavailable · choose a model' : '默认模型不可用，请选择' }}</option>
              <option v-for="m in synthStore.models" :key="m.id" :value="m.id">
                {{ m.id === "kokoro-multi-lang-v1_1" ? "Kokoro 1.1 · FP32" : m.id }} ({{ m.voiceCount }})
              </option>
            </select>
          </div>

          <!-- 语言筛选 -->
          <div class="space-y-1.5">
            <label for="tts-lang-select" class="block text-xs font-medium text-[var(--muted)]">
              {{ msg.languageLabel }}
            </label>
            <select
              id="tts-lang-select"
              v-model="synthStore.selectedLanguage"
              :disabled="!synthStore.installed"
              class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2.5 py-2 text-sm text-[var(--ink)] disabled:bg-[var(--bg)]"
              data-testid="tts-lang-select"
            >
              <option value="">{{ msg.allLanguages }}</option>
              <option v-for="lang in synthStore.availableLanguages" :key="lang" :value="lang">
                {{ languageLabel(lang) }}
              </option>
            </select>
          </div>

          <!-- 音色选择与试听 -->
          <div class="space-y-2">
            <div class="flex items-center justify-between">
              <label for="tts-voice-filter" class="text-xs font-medium text-[var(--muted)]">
                {{ msg.voiceLabel }} ({{ synthStore.filteredVoices.length }})
              </label>
            </div>
            <input
              id="tts-voice-filter"
              v-model="synthStore.voiceFilter"
              type="text"
              :disabled="!synthStore.installed"
              :placeholder="msg.voiceSearchPlaceholder"
              class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] px-2.5 py-1.5 text-xs text-[var(--ink)] focus:border-[var(--accent)] focus:bg-[var(--paper)] focus:outline-none"
              data-testid="tts-voice-filter"
            />

          </div>
          </div>
            <div
              class="max-h-[210px] space-y-1.5 overflow-y-auto pr-1"
              data-testid="tts-voice-list"
            >
              <div
                v-if="synthStore.filteredVoices.length === 0"
                class="rounded-[var(--radius-control)] border border-dashed border-[var(--line)] px-3 py-4 text-center text-xs text-[var(--muted)]"
              >
                {{ synthStore.installed ? msg.noMatchingVoice : msg.missingModelTitle }}
              </div>

              <div
                v-for="(voice, i) in synthStore.filteredVoices"
                :key="voice.id"
                class="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-control)] border px-2.5 py-2 transition"
                :class="
                  synthStore.selectedVoiceId === voice.id
                    ? 'border-[var(--accent)] bg-[var(--accent-light)]'
                    : 'border-transparent hover:bg-[var(--surface)]'
                "
                :data-testid="`voice-item-${voice.id}`"
              >
                <label class="flex min-w-0 flex-1 cursor-pointer items-center gap-2">
                  <input
                    v-model="synthStore.selectedVoiceId"
                    type="radio"
                    name="tts-voice"
                    :value="voice.id"
                    class="sr-only" :disabled="synthStore.isBusy || synthStore.isPreviewing"
                    @change="synthStore.chooseVoice(voice.id)"
                  />
                  <span class="voice-icon" :class="'shade-' + i % 3" aria-hidden="true"><AudioLines :size="17"/></span>
                  <div class="min-w-0">
                    <div class="flex flex-wrap items-center gap-1.5">
                      <span class="min-w-0 break-words text-sm font-medium text-[var(--ink)]">
                        {{ voiceDisplayName(voice) }}
                      </span>
                      <span
                        v-if="synthStore.selectedVoiceId === voice.id"
                        class="sr-only"
                      >
                        {{ msg.currentVoiceLabel }}
                      </span>
                      <span
                        v-else-if="synthStore.recentVoiceIds.includes(voice.id)"
                        class="rounded-full bg-[var(--bg)] px-1.5 py-0.5 text-xs font-medium text-[var(--muted)]"
                      >
                        {{ msg.recentVoiceLabel }}
                      </span>
                    </div>
                    <div class="break-all text-xs text-[var(--muted)]">
                      {{ voiceMetaLabel(voice) }}
                    </div>
                  </div>
                </label>

                <button
                  type="button"
                  class="v-btn v-btn-secondary !py-1 !px-2 !text-xs shrink-0 focus-visible:ring-2 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                  :disabled="
                    synthStore.isSynthesizing ||
                    synthStore.isPlaying ||
                    synthStore.isPreviewing ||
                    synthStore.exporting
                  "
                  :aria-label="previewAriaLabel(voice)"
                  :data-testid="`preview-voice-${voice.id}`"
                  @click="handlePreviewVoice(voice)"
                >
                  <Play :size="13" fill="currentColor" aria-hidden="true" />
                  <span class="sr-only">{{
                    synthStore.previewVoiceId === voice.id && synthStore.isPreviewing
                      ? msg.previewingBtn
                      : msg.previewVoiceBtn
                  }}</span>
                </button>
              </div>
            </div>

            <div
              v-if="synthStore.isPreviewing || synthStore.previewError"
              class="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-control)] bg-[var(--bg)] px-3 py-2 text-xs text-[var(--ink)]"
              :role="synthStore.previewError ? 'alert' : 'status'"
              data-testid="tts-preview-status"
            >
              <span class="min-w-0 break-words">
                <template v-if="synthStore.previewError">
                  {{ synthStore.previewError.message }}
                </template>
                <template v-else>
                  {{
                    msg.previewStatus.replace('{voice}', `${previewVoiceDisplay} (${synthStore.previewVoiceId})`)
                  }}
                </template>
              </span>
              <button
                v-if="synthStore.isPreviewing"
                type="button"
                class="v-btn v-btn-secondary !py-1 !px-2 !text-xs shrink-0 focus-visible:ring-2 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
                data-testid="tts-preview-stop-btn"
                @click="synthStore.stopPreview()"
              >
                <span>{{ msg.stopPreviewBtn }}</span>
              </button>
            </div>
          <!-- 语速与输出设备 -->
          <div class="controls" data-testid="tts-quick-controls">
          <div class="quick-voice min-w-0 space-y-1">
            <label for="tts-quick-voice" class="block v-text-aux font-medium text-[var(--muted)]">
              {{ locale === 'en' ? 'Voice' : '音色' }}
            </label>
            <select id="tts-quick-voice" :value="synthStore.selectedVoiceId" data-testid="tts-quick-voice"
              class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2 py-1.5 v-text-body"
              :disabled="synthStore.loadingVoices || !synthStore.installed || synthStore.isBusy || synthStore.isPreviewing"
              @change="synthStore.chooseVoice(($event.target as HTMLSelectElement).value)">
              <option v-if="!synthStore.selectedVoiceId" value="" disabled>{{ locale === 'en' ? 'Select a voice' : '选择音色' }}</option>
              <option v-for="voice in quickVoices" :key="voice.id" :value="voice.id">{{ voiceDisplayName(voice) }}</option>
            </select>
          </div>
          <!-- 语速调节 -->
          <div class="quick-voice min-w-0 space-y-1">
            <div class="flex items-center justify-between text-xs">
              <label for="tts-speed-range" class="font-medium text-[var(--muted)]">
                {{ msg.speedLabel }}
              </label>
              <span class="font-semibold text-[var(--ink)] tabular-nums" data-testid="tts-speed-value">
                {{ synthStore.speed.toFixed(1) }}×
              </span>
            </div>
            <input
              id="tts-speed-range"
              v-model.number="synthStore.speed"
              type="range"
              :min="synthStore.minSpeed"
              :max="synthStore.maxSpeed"
              step="0.1"
              :disabled="synthStore.isBusy || synthStore.isPreviewing"
              class="w-full accent-[var(--accent)]"
              data-testid="tts-speed-range"
            />
          </div>

        </div>
          <div class="space-y-1.5">
            <label for="tts-device-select" class="block text-xs font-medium text-[var(--muted)]">
              {{ msg.outputDeviceLabel }}
            </label>
            <select
              id="tts-device-select"
              :value="synthStore.selectedDeviceId"
              class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2.5 py-2 text-sm text-[var(--ink)]"
              data-testid="tts-device-select"
              @change="synthStore.selectOutputDevice(($event.target as HTMLSelectElement).value)"
            >
              <option value="">{{ msg.defaultDevice }}</option>
              <option v-for="dev in synthStore.outputDevices" :key="dev.id" :value="dev.id">
                {{ dev.name }}{{ dev.isDefault ? ' (Default)' : '' }}
              </option>
            </select>
          </div>
        </template>
      </aside>
      <section class="playback">
        <div class="border-t border-[var(--line)] pt-4">
          <p v-if="synthStore.completedSnapshot" class="mb-2 text-xs text-[var(--muted)]">{{ locale === 'en' ? 'Generated with' : '朗读模型' }} · {{ synthStore.completedSnapshot.modelId }}</p>
          <AudioPlayer
            :synth-state="synthStore.synthState"
            :play-state="synthStore.playState"
            :chunk-index="synthStore.chunkIndex"
            :total-chunks="synthStore.totalChunks"
            :played-bytes="synthStore.playedBytes"
            :total-bytes="synthStore.totalBytes"
            :sample-rate="synthStore.sampleRate"
            :duration-ms="synthStore.durationMs"
            :progress-percent="synthStore.progressPercent"
            :has-completed-audio="synthStore.hasCompletedAudio"
            :is-stale-completion="synthStore.isStaleCompletion"
            :can-export="synthStore.canExport"
            :exporting="synthStore.exporting"
            :export-result="synthStore.exportResult"
            :error="synthStore.error"
            @stop="synthStore.stopPlayback()"
            @cancel="synthStore.cancelSynthesis()"
            @export="synthStore.exportWAV()"
            @dismiss-error="synthStore.clearError()"
          />
        </div>
      </section>
    </div>

    <!-- 划词朗读快捷卡片 -->
    <section class="v-card p-5 space-y-3" data-testid="selection-tts-card">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 class="text-base font-semibold text-[var(--ink)]">{{ selTexts.title }}</h2>
          <p class="mt-0.5 text-xs text-[var(--muted)]">{{ selTexts.desc }}</p>
          <p class="mt-1 text-xs text-[var(--ink)]" data-testid="selection-tts-tray-guidance">
            {{ selTexts.trayGuidance }}
          </p>
        </div>
        <div class="flex items-center gap-2">
          <button
            v-if="selectionTtsStore.snapshot.state === 'speaking' || selectionTtsStore.snapshot.state === 'capturing'"
            type="button"
            data-testid="btn-stop-selection"
            class="v-btn v-btn-secondary !py-1.5 !px-3 !text-xs"
            @click="selectionTtsStore.stopSpeaking()"
          >
            {{ selTexts.stop }}
          </button>
        </div>
      </div>

      <div
        v-if="selectionTtsStore.lastError"
        data-testid="selection-tts-error"
        class="rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2 text-xs text-[var(--danger)]"
      >
        <strong>[{{ selectionTtsStore.lastError.code }}]</strong>
        {{ selectionTtsStore.lastError.message }}
      </div>

      <div
        v-else-if="selectionTtsStore.snapshot.state === 'speaking' || selectionTtsStore.snapshot.state === 'stopped'"
        data-testid="selection-tts-status"
        class="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-control)] bg-[var(--bg)] px-3 py-2 text-xs text-[var(--ink)]"
      >
        <span>
          {{ selectionTtsStore.snapshot.state === 'speaking' ? selTexts.speakingPrefix : selTexts.stoppedPrefix }}
          {{ selectionTtsStore.snapshot.previewText || selTexts.fallbackPreview }}
          <span v-if="selectionTtsStore.snapshot.targetApp" class="text-[var(--muted)]">
            （{{ selTexts.sourcePrefix }}{{ selectionTtsStore.snapshot.targetApp }}）
          </span>
        </span>
      </div>
    </section>
  </div>
</template>

<style scoped>
.reader { display:grid; grid-template-columns:minmax(0,1fr) minmax(16rem,35%); gap:20px 25px; }
.reader > section:first-child { padding:22px; }
.reader textarea { border:0; padding:4px 0; flex:1; min-height:11rem; background:transparent; line-height:2.1; font-size:.95rem; }
.reader > section:first-child > div:last-child { border-top:1px solid var(--line); padding-top:16px; }
.reader :is([data-testid=tts-clear-btn], [data-testid=tts-advanced] > div:first-child button) { color:var(--muted); border:0; box-shadow:none; }
.voices-toolbar { display:grid; grid-template-columns:42% 1fr; gap:10px; }
.voices-toolbar > div:first-child { grid-column:1 / -1; }
:is(.voices-toolbar > div:first-child,.voice-settings > div:last-child) { display:flex; align-items:center; justify-content:space-between; gap:10px; }
:is(.voices-toolbar > div:first-child,.voice-settings > div:last-child) select { max-width:66%; }
.voice-settings { padding-top:1px; }
.voice-settings :is(input[type=text],select) { height:2.18rem; padding:5px 10px; font-size:var(--text-aux); background:var(--bg); }
[data-testid=tts-voice-list] { max-height:11.6rem; }
[data-testid^=voice-item-]:focus-within { outline:2px solid var(--accent); outline-offset:-2px; }
[data-testid^=preview-voice-] { padding:0!important; width:31px; min-height:31px; border:0; color:var(--ink); border-radius:50%; background:var(--well); }
.voice-icon { display:grid; place-items:center; width:34px; height:34px; border-radius:50%; flex-shrink:0;
  background:linear-gradient(150deg,#71d3fc,#675bf6); color:white; }
.shade-1 { background:linear-gradient(150deg,#58d1d3,#2474a6); }
.shade-2 { background:linear-gradient(150deg,#ffb469,#dc5874); }
.controls,.voice-settings > div:last-child { padding-top:14px; border-top:1px solid var(--line); }
.quick-voice { display:none; }
.playback { grid-column:1/-1; padding:14px 20px; background:var(--surface); border-radius:14px; border:1px solid var(--line); }
.playback > div { padding:0; border:0; }
@container (max-width:42rem) {
  .reader { grid-template-columns:minmax(0,1fr); }
  .quick-voice { display:block; margin-bottom:12px; }
}
</style>
