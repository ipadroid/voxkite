<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AlertTriangle,
  ArrowLeft,
  ArrowRight,
  CheckCircle2,
  Download,
  Mic,
  RefreshCw,
  Settings,
  ShieldCheck,
  Sparkles,
  Square,
  X
} from 'lucide-vue-next'
import SpeechKit from './SpeechKit.vue'
import DownloadMeter from './DownloadMeter.vue'
import logoUrl from '@/assets/voxkite_logo.svg'
import { onboardingMessages } from '@/locales/onboarding'
import { useDialogFocus } from '@/composables/useDialogFocus'
import { getOnboardingBridge } from '@/services/onboarding'
import { useOnboardingStore } from '@/stores/onboarding'
import {
  EVENT_AUDIO_LEVEL,
  EVENT_MODEL_PROGRESS,
  type AudioLevelEvent,
  type CatalogModelItem,
  type ModelProgressEvent
} from '@/types/onboarding'

const { locale } = useI18n()
const store = useOnboardingStore()

const msg = computed(() =>
  locale.value === 'en' ? onboardingMessages.en : onboardingMessages['zh-CN']
)

const unsubs: Array<() => void> = []

function formatDiskBytes(bytes: number | null | undefined): string {
  if (bytes === null || bytes === undefined || bytes < 0) {
    return msg.value.step1.unknown
  }
  const gb = bytes / (1024 * 1024 * 1024)
  if (gb >= 1) {
    return `${gb.toFixed(1)} GB`
  }
  const mb = bytes / (1024 * 1024)
  return `${Math.round(mb)} MB`
}

function formatModelSize(bytes: number): string {
  if (!bytes || bytes <= 0) return ''
  const mb = bytes / (1024 * 1024)
  if (mb >= 1) return `${mb.toFixed(1)} MB`
  return `${Math.round(bytes / 1024)} KB`
}

const useKit = computed(() => store.recommendedModels.length === 2 &&
  store.recommendedModels.every(m => m.supportsKit && m.canDownload) &&
  store.recommendedModels.some(m => !isModelInstalled(m)))
function isModelInstalled(m: CatalogModelItem): boolean {
  const s = (m.state || '').toLowerCase()
  return (
    s === 'ready' ||
    s === 'loaded' ||
    s === 'loading' ||
    s === 'installed' ||
    store.modelProgressMap[m.id]?.stage === 'completed'
  )
}

function isModelBusy(m: CatalogModelItem): boolean {
  const stage = store.modelProgressMap[m.id]?.stage
  return stage === 'queued' || stage === 'downloading' || stage === 'verifying'
}

function modelStageText(m: CatalogModelItem): string {
  const stage = store.modelProgressMap[m.id]?.stage
  switch (stage) {
    case 'queued':
      return msg.value.step3.stageQueued
    case 'downloading':
      return msg.value.step3.stageDownloading
    case 'verifying':
      return msg.value.step3.stageVerifying
    case 'failed':
      return msg.value.step3.stageFailed
    case 'cancelled':
      return msg.value.step3.stageCancelled
    default:
      return ''
  }
}

function modelErrorText(modelID: string): string {
  const raw = store.modelErrorMap[modelID]
  if (!raw) return ''
  if (raw === 'LICENSE_NOT_ACCEPTED') {
    return msg.value.step3.licenseRequiredError
  }
  return raw
}

function permLabel(state: string | undefined): string {
  switch (state) {
    case 'granted':
      return msg.value.step2.permGranted
    case 'denied':
      return msg.value.step2.permDenied
    case 'not_determined':
      return msg.value.step2.permNotDetermined
    case 'restricted':
      return msg.value.step2.permRestricted
    default:
      return msg.value.step2.permUnknown
  }
}

const dialogRef = ref<HTMLElement | null>(null)
useDialogFocus(dialogRef, computed(() => store.wizardOpen), {
  onEscape: () => store.closeWizard(),
  initialFocusSelector: '[data-testid="wizard-close-btn"]'
})

onMounted(() => {
  const bridge = getOnboardingBridge()
  unsubs.push(
    bridge.onEvent<ModelProgressEvent>(EVENT_MODEL_PROGRESS, (payload) => {
      store.handleModelProgress(payload)
    })
  )
  unsubs.push(
    bridge.onEvent<AudioLevelEvent>(EVENT_AUDIO_LEVEL, (payload) => {
      store.handleAudioLevel(payload)
    })
  )
})

onUnmounted(() => {
  while (unsubs.length > 0) {
    const off = unsubs.pop()
    off?.()
  }
})
</script>

<template>
  <div
    v-if="store.wizardOpen"
    ref="dialogRef"
    class="fixed inset-0 z-50 flex items-center justify-center bg-[#17252E]/40 p-4"
    role="dialog"
    aria-modal="true"
    :aria-label="msg.title"
    data-testid="onboarding-wizard"
    @click.self="store.closeWizard()"
  >
    <div class="v-card flex w-full max-w-[680px] flex-col overflow-hidden bg-[var(--paper)] shadow-2xl">
      <!-- 顶部品牌标题栏 -->
      <div class="window-drag flex items-start justify-between gap-4 border-b border-[var(--line)] px-6 py-4">
        <div class="flex items-center gap-3.5">
          <img :src="logoUrl" alt="Voxkite" class="h-11 w-11 shrink-0 rounded-xl" />
          <div>
            <h2 class="text-lg font-bold text-[var(--ink)]">{{ msg.title }}</h2>
            <p class="mt-0.5 text-xs text-[var(--muted)]">{{ msg.subtitle }}</p>
          </div>
        </div>
        <button
          type="button"
          class="rounded-md p-1.5 text-[var(--muted)] hover:bg-[var(--bg)] hover:text-[var(--ink)] cursor-pointer"
          :aria-label="msg.closeAria"
          data-testid="wizard-close-btn"
          @click="store.closeWizard()"
        >
          <X class="h-4 w-4" aria-hidden="true" />
        </button>
      </div>

      <!-- 四步导航条 -->
      <nav
        class="grid grid-cols-4 gap-2 border-b border-[var(--line)] bg-[var(--bg)] px-6 py-3"
        aria-label="Onboarding steps"
      >
        <button
          v-for="(label, idx) in msg.steps"
          :key="label"
          type="button"
          class="flex items-center gap-2 rounded-[var(--radius-control)] px-2.5 py-1.5 text-left text-xs font-medium transition cursor-pointer"
          :class="
            idx === store.currentStep
              ? 'bg-[var(--accent)] text-[var(--on-accent)] shadow-xs'
              : idx < store.currentStep
                ? 'bg-[var(--green-light)] text-[var(--green)]'
                : 'bg-[var(--paper)] text-[var(--muted)] border border-[var(--line)]'
          "
          :aria-current="idx === store.currentStep ? 'step' : undefined"
          :data-testid="`wizard-step-tab-${idx}`"
          @click="store.goToStep(idx)"
        >
          <span class="inline-flex h-4 w-4 shrink-0 items-center justify-center rounded-full text-xs font-bold bg-black/10">
            {{ idx + 1 }}
          </span>
          <span class="truncate">{{ label }}</span>
        </button>
      </nav>

      <!-- 主体步骤内容 -->
      <div class="min-h-[320px] px-6 py-5">
        <!-- Step 1: 设备检测 -->
        <section v-if="store.currentStep === 0" data-testid="wizard-step-0">
          <div class="flex items-start justify-between gap-3">
            <div>
              <h3 class="text-base font-bold text-[var(--ink)]">{{ msg.step1.heading }}</h3>
              <p class="mt-0.5 text-xs text-[var(--muted)]">{{ msg.step1.desc }}</p>
            </div>
            <button
              type="button"
              class="inline-flex items-center gap-1.5 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2.5 py-1.5 text-xs font-medium text-[var(--ink)] hover:bg-[var(--bg)] cursor-pointer"
              :disabled="store.loadingEnv"
              data-testid="env-refresh-btn"
              @click="store.detectEnvironment()"
            >
              <RefreshCw class="h-3.5 w-3.5" :class="{ 'animate-spin': store.loadingEnv }" aria-hidden="true" />
              {{ msg.step1.refreshBtn }}
            </button>
          </div>

          <div
            v-if="store.envError"
            class="mt-3 rounded-lg border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2 text-xs text-[var(--danger)]"
          >
            {{ store.envError }}
          </div>

          <div class="mt-4 grid grid-cols-3 gap-3">
            <div class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3">
              <div class="text-xs text-[var(--muted)]">{{ msg.step1.osArch }}</div>
              <div class="mt-1 text-sm font-bold text-[var(--ink)]">
                {{ store.environment ? `${store.environment.os} / ${store.environment.arch}` : '—' }}
              </div>
            </div>
            <div class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3">
              <div class="text-xs text-[var(--muted)]">{{ msg.step1.cpuCores }}</div>
              <div class="mt-1 text-sm font-bold tabular-nums text-[var(--ink)]">
                {{ store.environment ? store.environment.cpuCores : '—' }}
              </div>
            </div>
            <div class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3">
              <div class="text-xs text-[var(--muted)]">{{ msg.step1.diskAvail }}</div>
              <div class="mt-1 text-sm font-bold tabular-nums text-[var(--ink)]">
                {{ formatDiskBytes(store.environment?.availableDiskBytes) }}
              </div>
            </div>
            <div class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3">
              <div class="text-xs text-[var(--muted)]">{{ msg.step1.profile }}</div>
              <div class="mt-1 text-sm font-bold text-[var(--ink)]">
                {{
                  store.environment?.recommendedProfile === 'balanced'
                    ? msg.step1.profileBalanced
                    : msg.step1.profileEco
                }}
              </div>
            </div>
            <div class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3">
              <div class="text-xs text-[var(--muted)]">{{ msg.step1.daemonStatus }}</div>
              <div
                class="mt-1 text-sm font-bold"
                :class="store.environment?.daemonConnected ? 'text-[var(--green)]' : 'text-[var(--warn)]'"
              >
                {{ store.environment?.daemonConnected ? msg.step1.connected : msg.step1.disconnected }}
              </div>
            </div>
            <div class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3">
              <div class="text-xs text-[var(--muted)]">{{ msg.step1.installedModels }}</div>
              <div class="mt-1 text-sm font-bold tabular-nums text-[var(--ink)]">
                {{ store.environment ? store.environment.verifiedInstalledModels.length : 0 }}
              </div>
            </div>
          </div>

          <div class="mt-4 flex items-center gap-2 rounded-lg border border-[var(--line)] bg-[var(--accent-light)] px-3 py-2.5 text-xs text-[var(--ink)]">
            <ShieldCheck class="h-4 w-4 shrink-0 text-[var(--accent)]" aria-hidden="true" />
            <span>{{ msg.step1.note }}</span>
          </div>
        </section>

        <!-- Step 2: 麦克风权限与试音 -->
        <section v-else-if="store.currentStep === 1" data-testid="wizard-step-1">
          <h3 class="text-base font-bold text-[var(--ink)]">{{ msg.step2.heading }}</h3>
          <p class="mt-0.5 text-xs text-[var(--muted)]">{{ msg.step2.desc }}</p>

          <!-- 真实权限状态条 -->
          <div class="mt-4 flex items-center justify-between gap-3 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] px-3.5 py-2.5">
            <div class="flex items-center gap-2 text-xs">
              <span class="font-semibold text-[var(--ink)]">{{ msg.step2.permTitle }}：</span>
              <span
                class="rounded-full px-2 py-0.5 text-xs font-semibold"
                :class="
                  store.environment?.permissions.microphone.granted
                    ? 'bg-[var(--green-light)] text-[var(--green)]'
                    : 'bg-[var(--warn-light)] text-[var(--warn)]'
                "
                data-testid="mic-perm-badge"
              >
                {{ permLabel(store.environment?.permissions.microphone.state) }}
              </span>
            </div>
            <div class="flex items-center gap-2">
              <button
                type="button"
                class="inline-flex items-center gap-1 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2.5 py-1 text-xs text-[var(--ink)] hover:bg-[var(--bg)] cursor-pointer"
                data-testid="mic-perm-refresh-btn"
                @click="store.refreshPermissions()"
              >
                <RefreshCw class="h-3 w-3" aria-hidden="true" />
                {{ msg.step2.refreshPerm }}
              </button>
              <button
                v-if="!store.environment?.permissions.microphone.granted"
                type="button"
                class="inline-flex items-center gap-1 rounded-[var(--radius-control)] bg-[var(--accent)] px-2.5 py-1 text-xs font-medium text-[var(--on-accent)] hover:opacity-95 cursor-pointer"
                data-testid="mic-open-settings-btn"
                @click="store.openPermissionSettings('microphone')"
              >
                <Settings class="h-3 w-3" aria-hidden="true" />
                {{ msg.step2.openSettings }}
              </button>
            </div>
          </div>

          <!-- 输入设备选择 -->
          <div class="mt-4">
            <div class="flex items-center justify-between">
              <label for="onboarding-mic-select" class="text-xs font-semibold text-[var(--ink)]">
                {{ msg.step2.deviceLabel }}
              </label>
              <button
                type="button"
                class="text-xs text-[var(--accent)] hover:underline cursor-pointer"
                @click="store.loadInputDevices()"
              >
                {{ msg.step2.deviceRefresh }}
              </button>
            </div>
            <select
              id="onboarding-mic-select"
              :value="store.selectedDeviceId"
              class="mt-1.5 w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-xs text-[var(--ink)]"
              @change="store.selectInputDevice(($event.target as HTMLSelectElement).value)"
            >
              <option v-if="store.devices.length === 0" value="default">
                {{ msg.step2.deviceDefault }}
              </option>
              <option v-for="dev in store.devices" :key="dev.id" :value="dev.id">
                {{ dev.name }}
              </option>
            </select>
          </div>

          <!-- 实时试音面板 -->
          <div class="mt-4 rounded-[var(--radius-control)] border border-[var(--line)] p-3.5">
            <div class="flex items-center justify-between text-xs">
              <span class="font-semibold text-[var(--ink)]">{{ msg.step2.levelLabel }}</span>
              <span class="text-[var(--muted)]">
                {{ store.micTestSession?.active ? msg.step2.levelActive : msg.step2.levelWaiting }}
              </span>
            </div>
            <div class="mt-3 flex h-8 items-end gap-1.5" aria-hidden="true">
              <div
                v-for="(val, idx) in store.micBars"
                :key="idx"
                class="flex-1 rounded-sm transition-all duration-75"
                :class="store.micTestSession?.active ? 'bg-[var(--accent)]' : 'bg-[var(--line)]'"
                :style="{ height: `${Math.max(12, Math.min(100, Math.round(val * 100)))}%` }"
              />
            </div>
            <div class="mt-3 flex items-center gap-2">
              <button
                v-if="!store.micTestSession?.active"
                type="button"
                class="inline-flex items-center gap-1.5 rounded-[var(--radius-control)] bg-[var(--accent)] px-3 py-1.5 text-xs font-medium text-[var(--on-accent)] hover:opacity-95 cursor-pointer"
                data-testid="mic-start-test-btn"
                @click="store.startMicTest()"
              >
                <Mic class="h-3.5 w-3.5" aria-hidden="true" />
                {{ msg.step2.startTest }}
              </button>
              <button
                v-else
                type="button"
                class="inline-flex items-center gap-1.5 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 text-xs font-medium text-[var(--ink)] hover:bg-[var(--bg)] cursor-pointer"
                data-testid="mic-stop-test-btn"
                @click="store.stopMicTest()"
              >
                <Square class="h-3.5 w-3.5" aria-hidden="true" />
                {{ msg.step2.stopTest }}
              </button>
            </div>
          </div>

          <div
            v-if="store.micError"
            class="mt-3 rounded-lg border border-[var(--warn-line)] bg-[var(--warn-light)] px-3 py-2 text-xs text-[var(--warn)]"
            data-testid="mic-error-banner"
          >
            {{ store.micError }}
          </div>

          <p class="mt-3 text-xs text-[var(--muted)]">{{ msg.step2.note }}</p>
        </section>

        <!-- Step 3: 推荐模型确认许可与下载校验 -->
        <section v-else-if="store.currentStep === 2" data-testid="wizard-step-2">
          <h3 class="text-base font-bold text-[var(--ink)]">{{ msg.step3.heading }}</h3>
          <p class="mt-0.5 text-xs text-[var(--muted)]">{{ msg.step3.desc }}</p>

          <div
            v-if="store.environment?.catalogError"
            class="mt-3 rounded-lg border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2 text-xs text-[var(--danger)]"
          >
            {{ store.environment.catalogError.message }}
          </div>

          <SpeechKit
            v-if="useKit" class="mt-3" :items="store.recommendedModels"
            :progress="store.modelProgressMap['dictation-basic']"
            :error="store.modelErrorMap['dictation-basic']"
            @install="store.toggleLicenseAccepted('dictation-basic', true); store.installModel('dictation-basic')"
            @cancel="store.cancelInstall('dictation-basic')"
          />
          <div class="mt-3 space-y-3">
            <div
              v-for="model in (useKit ? [] : store.recommendedModels)"
              :key="model.id"
              class="rounded-[var(--radius-control)] border border-[var(--line)] p-3.5"
              :data-testid="`model-card-${model.id}`"
            >
              <div class="flex items-start justify-between gap-3">
                <div>
                  <div class="flex items-center gap-2">
                    <span class="text-sm font-bold text-[var(--ink)]">{{ model.id }}</span>
                    <span class="rounded bg-[var(--bg)] px-1.5 py-0.5 text-xs font-medium uppercase text-[var(--muted)]">
                      {{ model.task }}
                    </span>
                    <span v-if="model.archiveSizeBytes > 0" class="text-xs text-[var(--muted)]">
                      {{ formatModelSize(model.archiveSizeBytes) }}
                    </span>
                  </div>
                  <div class="mt-1 text-xs text-[var(--muted)]">
                    {{ msg.step3.licenseLabel }}: {{ model.license }}
                  </div>
                </div>

                <span
                  v-if="isModelInstalled(model)"
                  class="inline-flex items-center gap-1 rounded-full bg-[var(--green-light)] px-2.5 py-0.5 text-xs font-semibold text-[var(--green)]"
                  :data-testid="`model-installed-${model.id}`"
                >
                  <CheckCircle2 class="h-3.5 w-3.5" aria-hidden="true" />
                  {{ msg.step3.installedBadge }}
                </span>
                <span
                  v-else
                  class="rounded-full bg-[var(--bg)] px-2.5 py-0.5 text-xs font-medium text-[var(--muted)]"
                >
                  {{ msg.step3.notInstalledBadge }}
                </span>
              </div>

              <div
                v-if="model.commercialWarning && !isModelInstalled(model)"
                class="mt-2 flex items-center gap-1.5 rounded bg-[var(--warn-light)] px-2.5 py-1.5 text-xs text-[var(--warn)]"
              >
                <AlertTriangle class="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
                <span>{{ msg.step3.commercialWarning }}</span>
              </div>

              <!-- 未安装且非运行中时显示许可确认与下载按钮 -->
              <div v-if="!isModelInstalled(model) && !isModelBusy(model)" class="mt-3">
                <label class="flex items-start gap-2 text-xs text-[var(--ink)] cursor-pointer">
                  <input
                    type="checkbox"
                    class="mt-0.5 rounded border-[var(--line)] accent-[var(--accent)]"
                    :checked="Boolean(store.acceptedLicenses[model.id])"
                    :data-testid="`license-checkbox-${model.id}`"
                    @change="store.toggleLicenseAccepted(model.id, ($event.target as HTMLInputElement).checked)"
                  />
                  <span>{{ msg.step3.acceptLicensePrefix }} {{ model.license }}</span>
                </label>

                <div class="mt-2.5 flex items-center gap-2">
                  <button
                    type="button"
                    class="inline-flex items-center gap-1.5 rounded-[var(--radius-control)] bg-[var(--accent)] px-3 py-1.5 text-xs font-medium text-[var(--on-accent)] hover:opacity-95 cursor-pointer"
                    :data-testid="`install-btn-${model.id}`"
                    @click="store.installModel(model.id)"
                  >
                    <Download class="h-3.5 w-3.5" aria-hidden="true" />
                    {{
                      store.modelProgressMap[model.id]?.stage === 'failed'
                        ? msg.step3.retryBtn
                        : msg.step3.installBtn
                    }}
                  </button>
                </div>
              </div>

              <!-- 下载中不定进度条 + 取消 -->
              <div v-if="isModelBusy(model)" class="mt-3" :data-testid="`progress-box-${model.id}`">
                <div class="flex items-center justify-between text-xs">
                  <span class="font-medium text-[var(--accent)]">{{ modelStageText(model) }}</span>
                  <button
                    type="button"
                    class="rounded border border-[var(--line)] px-2 py-0.5 text-xs text-[var(--ink)] hover:bg-[var(--bg)] cursor-pointer"
                    v-if="store.modelProgressMap[model.id]?.cancelable !== false"
                    :data-testid="`cancel-btn-${model.id}`"
                    @click="store.cancelInstall(model.id)"
                  >
                    {{ msg.step3.cancelBtn }}
                  </button>
                </div>
                <DownloadMeter :progress="store.modelProgressMap[model.id]"/>
              </div>

              <!-- 错误提示 -->
              <div
                v-if="modelErrorText(model.id)"
                class="mt-2.5 rounded border border-[var(--danger-line)] bg-[var(--danger-light)] px-2.5 py-1.5 text-xs text-[var(--danger)]"
                :data-testid="`model-error-${model.id}`"
              >
                {{ modelErrorText(model.id) }}
              </div>
            </div>

            <!-- 其他能力按需启用说明 -->
            <div class="flex items-center justify-between rounded-[var(--radius-control)] border border-dashed border-[var(--line)] bg-[var(--bg)] px-3.5 py-2.5 text-xs">
              <div>
                <div class="font-semibold text-[var(--ink)]">{{ msg.step3.otherTitle }}</div>
                <div class="mt-0.5 text-[var(--muted)]">{{ msg.step3.otherDesc }}</div>
              </div>
              <span class="rounded-full border border-[var(--line)] bg-[var(--paper)] px-2.5 py-0.5 text-xs text-[var(--muted)]">
                {{ msg.step3.otherBadge }}
              </span>
            </div>
          </div>

          <p class="mt-3 text-xs text-[var(--muted)]">{{ msg.step3.safetyNote }}</p>
        </section>

        <!-- Step 4: 首次体验 -->
        <section v-else data-testid="wizard-step-3">
          <h3 class="text-base font-bold text-[var(--ink)]">{{ msg.step4.heading }}</h3>
          <p class="mt-0.5 text-xs text-[var(--muted)]">{{ msg.step4.desc }}</p>

          <div class="mt-4 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3.5">
            <div class="text-xs font-semibold text-[var(--ink)]">{{ msg.step4.shortcutTitle }}</div>
            <div class="mt-2 flex items-center gap-2 text-xs">
              <kbd class="rounded border border-[var(--line)] bg-[var(--paper)] px-2 py-1 font-mono text-xs font-semibold text-[var(--ink)]">
                {{ locale === 'en' ? 'Right Option' : '右 Option' }}
              </kbd>
              <span class="text-[var(--muted)]">{{ msg.step4.shortcutHint }}</span>
            </div>
          </div>

          <!-- 辅助功能按需引导 -->
          <div class="mt-3 flex items-center justify-between gap-3 rounded-[var(--radius-control)] border border-[var(--line)] px-3.5 py-2.5 text-xs">
            <div>
              <div class="font-semibold text-[var(--ink)]">{{ msg.step4.accessibilityTitle }}</div>
              <div class="mt-0.5 text-[var(--muted)]">
                {{
                  store.environment?.permissions.accessibility.granted
                    ? msg.step4.accessibilityGranted
                    : msg.step4.accessibilityPending
                }}
              </div>
            </div>
            <button
              v-if="!store.environment?.permissions.accessibility.granted"
              type="button"
              class="shrink-0 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2.5 py-1 text-xs text-[var(--ink)] hover:bg-[var(--bg)] cursor-pointer"
              @click="store.openPermissionSettings('accessibility')"
            >
              {{ msg.step2.openSettings }}
            </button>
          </div>

          <!-- 快速语音识别体验 -->
          <div class="mt-4 rounded-[var(--radius-control)] border border-[var(--line)] p-3.5">
            <div class="flex items-center gap-2">
              <button
                v-if="store.quickASRState !== 'recording' && store.quickASRState !== 'processing'"
                type="button"
                class="inline-flex items-center gap-1.5 rounded-[var(--radius-control)] bg-[var(--accent)] px-3 py-1.5 text-xs font-medium text-[var(--on-accent)] hover:opacity-95 cursor-pointer"
                data-testid="quick-asr-start-btn"
                @click="store.startQuickASR()"
              >
                <Sparkles class="h-3.5 w-3.5" aria-hidden="true" />
                {{ msg.step4.startQuick }}
              </button>
              <button
                v-if="store.quickASRState === 'recording'"
                type="button"
                class="inline-flex items-center gap-1.5 rounded-[var(--radius-control)] bg-[var(--green)] px-3 py-1.5 text-xs font-medium text-[var(--paper)] hover:opacity-95 cursor-pointer"
                data-testid="quick-asr-stop-btn"
                @click="store.stopQuickASR()"
              >
                <Square class="h-3.5 w-3.5" aria-hidden="true" />
                {{ msg.step4.stopQuick }}
              </button>
              <button
                v-if="store.quickASRState === 'recording'"
                type="button"
                class="rounded-[var(--radius-control)] border border-[var(--line)] px-3 py-1.5 text-xs text-[var(--ink)] hover:bg-[var(--bg)] cursor-pointer"
                @click="store.cancelQuickASR()"
              >
                {{ msg.step4.cancelQuick }}
              </button>
              <span v-if="store.quickASRState === 'recording'" class="text-xs text-[var(--accent)]">
                {{ msg.step4.quickRecording }}
              </span>
              <span v-if="store.quickASRState === 'processing'" class="text-xs text-[var(--muted)]">
                {{ msg.step4.quickProcessing }}
              </span>
            </div>

            <div
              v-if="store.quickASRResult"
              class="mt-3 rounded bg-[var(--green-light)] px-3 py-2 text-xs text-[var(--ink)]"
              data-testid="quick-asr-result"
            >
              <div class="font-semibold text-[var(--green)]">{{ msg.step4.quickResultLabel }}</div>
              <p class="mt-1">{{ store.quickASRResult.text }}</p>
            </div>

            <div
              v-if="store.quickASRError"
              class="mt-3 rounded border border-[var(--warn-line)] bg-[var(--warn-light)] px-3 py-2 text-xs text-[var(--warn)]"
            >
              {{ store.quickASRError }}
            </div>
          </div>

          <p class="mt-3 text-xs text-[var(--muted)]">{{ msg.step4.footerNote }}</p>
        </section>
      </div>

      <!-- 底部操作栏 -->
      <div class="flex items-center justify-between border-t border-[var(--line)] bg-[var(--bg)] px-6 py-3.5">
        <button
          type="button"
          class="rounded-[var(--radius-control)] px-3 py-1.5 text-xs font-medium text-[var(--muted)] hover:bg-[var(--paper)] hover:text-[var(--ink)] cursor-pointer"
          data-testid="wizard-skip-btn"
          @click="store.skipWizard()"
        >
          {{ msg.skipBtn }}
        </button>

        <div class="flex items-center gap-2">
          <button
            v-if="store.currentStep > 0"
            type="button"
            class="inline-flex items-center gap-1 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 text-xs font-medium text-[var(--ink)] hover:bg-[var(--bg)] cursor-pointer"
            data-testid="wizard-prev-btn"
            @click="store.prevStep()"
          >
            <ArrowLeft class="h-3.5 w-3.5" aria-hidden="true" />
            {{ msg.prevBtn }}
          </button>

          <button
            type="button"
            class="inline-flex items-center gap-1 rounded-[var(--radius-control)] bg-[var(--accent)] px-4 py-1.5 text-xs font-medium text-[var(--on-accent)] hover:opacity-95 cursor-pointer"
            data-testid="wizard-next-btn"
            @click="store.nextStep()"
          >
            <span>{{ store.currentStep === 3 ? msg.finishBtn : msg.nextBtn }}</span>
            <ArrowRight v-if="store.currentStep < 3" class="h-3.5 w-3.5" aria-hidden="true" />
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.indeterminate-bar {
  animation: voxkite-indeterminate 1.2s ease-in-out infinite;
}

@keyframes voxkite-indeterminate {
  0% {
    transform: translateX(-100%);
  }
  100% {
    transform: translateX(300%);
  }
}
</style>
