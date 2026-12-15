<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AlertCircle,
  CheckCircle2,
  Download,
  Loader2,
  Square,
  Volume2,
  X
} from 'lucide-vue-next'
import { ttsMessages } from '@/locales/tts'
import type {
  ExportWAVResult,
  PlayState,
  ServiceError,
  SynthState
} from '@/types/synthesis'

const props = defineProps<{
  synthState: SynthState
  playState: PlayState
  chunkIndex: number
  totalChunks: number
  playedBytes: number
  totalBytes: number
  sampleRate: number
  durationMs: number
  progressPercent: number
  hasCompletedAudio: boolean
  isStaleCompletion: boolean
  canExport: boolean
  exporting: boolean
  exportResult: ExportWAVResult | null
  error: ServiceError | null
}>()

const emit = defineEmits<{
  stop: []
  cancel: []
  export: []
  dismissError: []
}>()

const { locale } = useI18n()
const msg = computed(() => (locale.value.startsWith('en') ? ttsMessages.en : ttsMessages['zh-CN']))

const synthPillClass = computed(() => {
  switch (props.synthState) {
    case 'synthesizing':
      return 'bg-[var(--accent-light)] text-[var(--accent)]'
    case 'completed':
      return 'bg-[var(--green-light)] text-[var(--green)]'
    case 'error':
      return 'bg-[var(--danger-light)] text-[var(--danger)]'
    default:
      return 'bg-[var(--bg)] text-[var(--muted)]'
  }
})

const playPillClass = computed(() => {
  switch (props.playState) {
    case 'playing':
      return 'bg-[var(--accent-light)] text-[var(--accent)]'
    case 'error':
      return 'bg-[var(--danger-light)] text-[var(--danger)]'
    default:
      return 'bg-[var(--bg)] text-[var(--muted)]'
  }
})

const playedDurationLabel = computed(() => {
  if (!props.sampleRate || !props.playedBytes) return '00:00'
  const bytesPerSec = props.sampleRate * 2 // 16-bit mono
  const sec = Math.floor(props.playedBytes / bytesPerSec)
  return formatSeconds(sec)
})

const totalDurationLabel = computed(() => {
  if (!props.durationMs) return '00:00'
  return formatSeconds(Math.round(props.durationMs / 1000))
})

const exportSuccessText = computed(() => {
  if (!props.exportResult) return ''
  const kb = `${Math.max(1, Math.round(props.exportResult.bytesWritten / 1024))} KB`
  const dur = `${(props.exportResult.durationMs / 1000).toFixed(1)}s`
  return msg.value.exportSuccess.replace('{size}', kb).replace('{duration}', dur)
})

function formatSeconds(totalSec: number): string {
  const m = Math.floor(totalSec / 60)
  const s = totalSec % 60
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
}
</script>

<template>
  <div class="space-y-3" data-testid="audio-player">
    <div
      v-if="error"
      class="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2 text-xs text-[var(--danger)]"
      role="alert"
      data-testid="tts-error-banner"
    >
      <div class="flex min-w-0 items-center gap-2">
        <AlertCircle class="h-4 w-4 shrink-0" aria-hidden="true" />
        <span class="min-w-0 break-words">{{ error.code === 'INVALID_ARGUMENT' ? msg.invalidSpeech : error.message }}</span>
      </div>
      <button
        type="button"
        class="shrink-0 text-[var(--danger)] hover:opacity-75 focus-visible:ring-2 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
        :aria-label="msg.closeLabel"
        @click="emit('dismissError')"
      >
        <X class="h-4 w-4" aria-hidden="true" />
      </button>
    </div>
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex min-w-0 items-center gap-2">
        <Volume2 class="h-4 w-4 shrink-0 text-[var(--muted)]" aria-hidden="true" />
        <h3 class="text-sm font-semibold text-[var(--ink)]">{{ msg.playerTitle }}</h3>
      </div>

      <span v-if="synthState === 'idle' && playState === 'idle'" class="text-xs text-[var(--muted)]">
        {{ locale === 'en' ? 'Generate speech to preview it here.' : '生成语音后可在这里试听。' }}
      </span>
      <div :class="{ 'sr-only': synthState === 'idle' && playState === 'idle' }" class="flex flex-wrap items-center gap-2 text-xs font-medium">
        <span
          class="inline-flex items-center gap-1 rounded-full px-2.5 py-0.5"
          :class="synthPillClass"
          data-testid="synth-state-badge"
        >
          <Loader2
            v-if="synthState === 'synthesizing'"
            class="h-3 w-3 animate-spin"
            aria-hidden="true"
          />
          <span>{{ msg.synthStateLabel }}: {{ msg.synthStates[synthState] }}</span>
        </span>

        <span
          class="inline-flex items-center gap-1 rounded-full px-2.5 py-0.5"
          :class="playPillClass"
          data-testid="play-state-badge"
        >
          <span>{{ msg.playStateLabel }}: {{ msg.playStates[playState] }}</span>
        </span>

        <span
          v-if="totalChunks > 0"
          class="rounded-full bg-[var(--bg)] px-2.5 py-0.5 text-[var(--muted)] tabular-nums"
          data-testid="chunk-progress-badge"
        >
          {{
            msg.chunkProgress
              .replace('{current}', String(chunkIndex))
              .replace('{total}', String(totalChunks))
          }}
        </span>
      </div>
    </div>

    <div
      v-if="isStaleCompletion"
      class="flex flex-wrap items-center gap-2 rounded-[var(--radius-control)] border border-[var(--warn-line)] bg-[var(--warn-light)] px-3 py-2 text-xs text-[var(--ink)]"
      role="status"
      data-testid="player-stale-banner"
    >
      <span class="rounded-full bg-[var(--paper)] px-2 py-0.5 font-medium">
        {{ msg.previousVersionBadge }}
      </span>
      <span class="min-w-0 break-words">{{ msg.staleBanner }}</span>
    </div>

    <div v-if="synthState !== 'idle' || playState !== 'idle'" class="rounded-[var(--radius-card)] border border-[var(--line)] bg-[var(--bg)] px-4 py-3">
      <div class="flex flex-wrap items-center gap-3">
        <button
          v-if="synthState === 'synthesizing'"
          type="button"
          class="flex h-9 w-9 shrink-0 items-center justify-center rounded-full border border-[var(--line)] bg-[var(--paper)] text-[var(--danger)] transition hover:bg-[var(--danger-light)] focus-visible:ring-2 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
          :aria-label="msg.cancelBtn"
          data-testid="player-cancel-synth-btn"
          @click="emit('cancel')"
        >
          <Square class="h-3.5 w-3.5 fill-current" aria-hidden="true" />
        </button>

        <button
          v-else-if="playState === 'playing'"
          type="button"
          class="flex h-9 w-9 shrink-0 items-center justify-center rounded-full border border-[var(--line)] bg-[var(--paper)] text-[var(--danger)] transition hover:bg-[var(--danger-light)] focus-visible:ring-2 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
          :aria-label="msg.stopBtn"
          data-testid="player-stop-btn"
          @click="emit('stop')"
        >
          <Square class="h-3.5 w-3.5 fill-current" aria-hidden="true" />
        </button>

        <span
          v-else
          class="flex h-9 w-9 shrink-0 items-center justify-center rounded-full bg-[var(--paper)] text-[var(--muted)]"
          aria-hidden="true"
          data-testid="player-idle-icon"
        >
          <Volume2 class="h-4 w-4" />
        </span>

        <div class="min-w-0 flex-1 space-y-1.5">
          <div class="h-2 w-full overflow-hidden rounded-full bg-[var(--line)]">
            <div
              class="h-full rounded-full bg-[var(--accent)] transition-all duration-150"
              :style="{ width: `${progressPercent}%` }"
              data-testid="player-progress-bar"
            />
          </div>
          <div class="flex flex-wrap items-center justify-between gap-x-3 text-xs text-[var(--muted)] tabular-nums">
            <span>{{ sampleRate > 0 ? `${sampleRate} Hz · PCM16` : '—' }}</span>
            <span data-testid="player-duration">
              {{ playedDurationLabel }} / {{ totalDurationLabel }}
            </span>
          </div>
        </div>
      </div>
    </div>

    <div class="flex flex-wrap items-center justify-end gap-2">
      <span
        v-if="hasCompletedAudio"
        class="mr-auto min-w-0 break-words text-xs text-[var(--muted)]"
        data-testid="player-no-replay-hint"
      >
        {{ msg.noCacheReplayHint }}
      </span>

      <button
        v-if="hasCompletedAudio"
        type="button"
        class="v-btn v-btn-secondary focus-visible:ring-2 focus-visible:ring-[var(--accent)] focus-visible:outline-none"
        :disabled="!canExport || exporting"
        :title="msg.exportHint"
        data-testid="player-export-btn"
        @click="emit('export')"
      >
        <Loader2 v-if="exporting" class="h-4 w-4 animate-spin" aria-hidden="true" />
        <Download v-else class="h-4 w-4" aria-hidden="true" />
        <span>{{ exporting ? msg.exportingBtn : msg.exportCurrentBtn }}</span>
      </button>
    </div>

    <div
      v-if="exportResult && !isStaleCompletion"
      class="flex flex-wrap items-center gap-2 rounded-[var(--radius-control)] border border-[var(--green-line)] bg-[var(--green-light)] px-3 py-2 text-xs text-[var(--green)]"
      data-testid="export-success-banner"
    >
      <CheckCircle2 class="h-4 w-4 shrink-0" aria-hidden="true" />
      <span class="min-w-0 break-all">{{ exportSuccessText }} · {{ exportResult.outputPath }}</span>
    </div>
  </div>
</template>
