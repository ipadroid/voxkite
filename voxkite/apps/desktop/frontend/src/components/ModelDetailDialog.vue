<script setup lang="ts">
import { LOCAL_PARAKEET_ID } from '@/types/models'
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AlertTriangle,
  Check,
  Copy,
  Download,
  ExternalLink,
  FileCheck2,
  Lock,
  Play,
  RotateCcw,
  ShieldAlert,
  Square,
  Trash2,
  X
} from 'lucide-vue-next'
import { modelsMessages } from '@/locales/models'
import { useDialogFocus } from '@/composables/useDialogFocus'
import type { AbilityGroup, ModelDetail, ModelProgressEvent, ServiceError } from '@/types/models'

const props = defineProps<{
  open: boolean
  detail: ModelDetail | null
  loading: boolean
  busy: boolean
  acceptedLicense: boolean
  progress?: ModelProgressEvent
  externalOwnership: boolean
  managed?: boolean
  actionError?: ServiceError | null
}>()

const emit = defineEmits<{
  (e: 'local-parakeet', enabled: boolean): void
  (e: 'close'): void
  (e: 'update:accepted-license', val: boolean): void
  (e: 'install', id: string): void
  (e: 'cancel-install', id: string): void
  (e: 'load', id: string): void
  (e: 'unload', id: string): void
  (e: 'delete', id: string): void
  (e: 'verify', id: string): void
}>()

const { locale } = useI18n()
const msg = computed(() => (locale.value === 'en' ? modelsMessages.en : modelsMessages['zh-CN']))

const confirmDeleteOpen = ref(false)
const localLicenseWarning = ref('')
const dialogRef = ref<HTMLElement | null>(null)
const deletePending = ref(false)
const copiedKey = ref('')
const copyFailed = ref(false)
let copyResetTimer: ReturnType<typeof setTimeout> | null = null

function clearCopyResetTimer() {
  if (copyResetTimer !== null) {
    clearTimeout(copyResetTimer)
    copyResetTimer = null
  }
}

async function copyUrl(url: string, key: string) {
  if (!url) return
  clearCopyResetTimer()
  copiedKey.value = ''
  copyFailed.value = false
  try {
    await navigator.clipboard.writeText(url)
    copiedKey.value = key
    clearCopyResetTimer()
    copyResetTimer = setTimeout(() => {
      if (copiedKey.value === key) copiedKey.value = ''
      copyResetTimer = null
    }, 1500)
  } catch {
    copyFailed.value = true
  }
}

onBeforeUnmount(() => {
  clearCopyResetTimer()
})

interface DeleteSnapshot {
  id: string
  version: string
  spaceBytes: number
  abilityGroup: AbilityGroup | ''
  task: string
}

const deleteSnapshot = ref<DeleteSnapshot | null>(null)

function focusDeleteTrigger() {
  void nextTick(() => {
    dialogRef.value?.querySelector<HTMLElement>('[data-testid="dialog-delete-btn"]')?.focus()
  })
}

function cancelDeleteConfirm() {
  if (deletePending.value || props.busy) return
  confirmDeleteOpen.value = false
  deleteSnapshot.value = null
  focusDeleteTrigger()
}

const { focusInitial } = useDialogFocus(dialogRef, computed(() => props.open), {
  onEscape: () => {
    if (confirmDeleteOpen.value) {
      cancelDeleteConfirm()
      return
    }
    if (deletePending.value) return
    emit('close')
  },
  initialFocusSelector: () =>
    confirmDeleteOpen.value ? '[data-testid="cancel-delete-btn"]' : undefined
})

watch(confirmDeleteOpen, (open) => {
  if (open) {
    void nextTick(() => focusInitial())
  }
})

watch(
  () => props.open,
  (isOpen) => {
    if (!isOpen) {
      confirmDeleteOpen.value = false
      deleteSnapshot.value = null
      deletePending.value = false
      localLicenseWarning.value = ''
      copiedKey.value = ''
      copyFailed.value = false
      clearCopyResetTimer()
    }
  }
)

watch(
  () => props.detail?.id,
  () => {
    // 确认期间冻结目标：列表/详情刷新不得替换已确认的删除对象，故不重置快照
    if (confirmDeleteOpen.value || deletePending.value) return
    deleteSnapshot.value = null
    localLicenseWarning.value = ''
    copiedKey.value = ''
    copyFailed.value = false
    clearCopyResetTimer()
  }
)

// 删除结果以父级 busy 跌落为准：无错误才关闭确认；有错误保留确认可重试，不误报成功
watch(
  () => props.busy,
  (busy, wasBusy) => {
    if (!deletePending.value || busy || !wasBusy) return
    deletePending.value = false
    if (!props.actionError) {
      confirmDeleteOpen.value = false
      deleteSnapshot.value = null
      void nextTick(() => focusInitial())
    }
  }
)

// 父级若只回传错误而不切换 busy，同样结束进行中状态并保留确认可重试
watch(
  () => props.actionError,
  (err, wasErr) => {
    if (deletePending.value && err && !wasErr) {
      deletePending.value = false
    }
  }
)

// 父级若以刷新详情回传已删除状态（ABSENT），视为成功并关闭确认
watch(
  () => props.detail?.state,
  (state) => {
    const snap = deleteSnapshot.value
    if (!deletePending.value || !snap || props.detail?.id !== snap.id) return
    const normalized = (state || '').toUpperCase()
    if (normalized === 'ABSENT' || normalized === 'NOT_INSTALLED') {
      deletePending.value = false
      confirmDeleteOpen.value = false
      deleteSnapshot.value = null
      void nextTick(() => focusInitial())
    }
  }
)

const snapshotAbilityLabel = computed(() => {
  const snap = deleteSnapshot.value
  if (!snap) return ''
  const tabs = msg.value.tabs as Record<string, string>
  const ability = snap.abilityGroup ? (tabs[snap.abilityGroup] ?? '') : ''
  const task = snap.task ? snap.task.toUpperCase() : ''
  const base = ability || msg.value.overview.unknown
  return task ? `${base}（${task}）` : base
})

const effectiveProgress = computed(() => props.progress ?? props.detail?.activeOperation)

const isDownloading = computed(() => {
  const st = effectiveProgress.value?.stage
  return st === 'queued' || st === 'downloading' || st === 'verifying'
})

const isKws = computed(() =>
  props.detail?.abilityGroup === 'kws' || props.detail?.task === 'kws'
)

const canDeleteWake = computed(() => Boolean(props.detail?.canDelete && !props.detail.wakeEnabled &&
  !props.detail.leaseProtected && !props.externalOwnership && !isDownloading.value && props.detail.wakePhase !== 'installing'))
const wakePercent = computed(() => {
  const progress = effectiveProgress.value
  if (!isKws.value || !progress || progress.bytesTotal <= 0) return null
  return Math.min(100, Math.round(100 * progress.bytesDone / progress.bytesTotal))
})
const isDamaged = computed(() => isKws.value && props.detail?.integrity === 'damaged')

const kwsPhaseText = computed(() => {
  const phase = props.detail?.wakePhase
  if (!phase) return msg.value.overview.unknown
  return (msg.value.kws.phases as Record<string, string>)[phase] ?? phase
})

const kwsReasonText = computed(() => {
  const reason = props.detail?.wakeReason
  if (!reason) return ''
  return (msg.value.kws.reasons as Record<string, string>)[reason] ?? reason
})

const integrityText = computed(() => {
  const integrity = props.detail?.integrity
  if (!integrity) return ''
  return (msg.value.kws.integrity as Record<string, string>)[integrity] ?? integrity
})

const isFailed = computed(() => {
  return (
    effectiveProgress.value?.stage === 'failed' ||
    props.detail?.state === 'FAILED' ||
    props.detail?.state === 'failed' ||
    isDamaged.value ||
    (isKws.value && props.detail?.wakePhase === 'error')
  )
})

const urlMetadata = computed(() => {
  // 按实际下载地址 -> 附属文件地址 -> 上游来源的优先级去重，相同地址只显示一次
  const seen = new Set<string>()
  const downloadUrl = (props.detail?.downloadUrl ?? '').trim()
  if (downloadUrl) {
    seen.add(downloadUrl)
  }

  const companions: Array<{ relativePath: string; url: string }> = []
  for (const item of props.detail?.downloadCompanions ?? []) {
    const url = (item.url ?? '').trim()
    if (!url || seen.has(url)) continue
    seen.add(url)
    companions.push({ relativePath: item.relativePath, url })
  }

  const rawSourceUrl = (props.detail?.sourceUrl ?? '').trim()
  const sourceUrl = rawSourceUrl && !seen.has(rawSourceUrl) ? rawSourceUrl : ''

  return { downloadUrl, companions, sourceUrl }
})

const hasAnyUrlSection = computed(
  () =>
    Boolean(urlMetadata.value.downloadUrl) ||
    urlMetadata.value.companions.length > 0 ||
    Boolean(urlMetadata.value.sourceUrl)
)

const isInstalled = computed(() => {
  if (isKws.value) return props.detail?.integrity === 'valid'
  const st = props.detail?.state ?? ''
  return props.detail?.installedOnDisk || st !== '' && st !== 'ABSENT' && st !== 'not_installed' && st !== 'unknown'
})

const isLoaded = computed(() => {
  const st = props.detail?.state ?? ''
  return st === 'READY' || st === 'loaded'
})

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return msg.value.overview.unknown
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

function openDeleteConfirm() {
  if (!props.detail || props.busy || deletePending.value || confirmDeleteOpen.value) return
  deleteSnapshot.value = {
    id: props.detail.id,
    version: props.detail.version || '',
    spaceBytes: props.detail.diskSizeBytes ?? 0,
    abilityGroup: (props.detail.abilityGroup || '') as AbilityGroup | '',
    task: props.detail.task || ''
  }
  confirmDeleteOpen.value = true
}

function handleInstallClick() {
  if (!props.detail) return
  if ((!isKws.value || props.detail.requiresLicenseConfirm) && !props.acceptedLicense) {
    localLicenseWarning.value = msg.value.detail.licenseRequiredError
    return
  }
  localLicenseWarning.value = ''
  emit('install', props.detail.id)
}

function handleDeleteConfirm() {
  const snap = deleteSnapshot.value
  if (!snap || deletePending.value || props.busy) return
  if (props.detail?.leaseProtected && props.detail.id === snap.id) return
  if (isKws.value && !canDeleteWake.value) return
  deletePending.value = true
  emit('delete', snap.id)
}
</script>

<template>
  <div
    v-if="open"
    ref="dialogRef"
    class="fixed inset-0 z-50 flex items-center justify-center bg-black/35 p-4"
    role="dialog"
    aria-modal="true"
    data-testid="model-detail-dialog"
    @click.self="confirmDeleteOpen ? cancelDeleteConfirm() : emit('close')"
  >
    <div class="v-card flex max-h-[88vh] w-full max-w-2xl flex-col overflow-hidden shadow-xl">
      <!-- 头部 -->
      <div class="window-drag flex items-center justify-between border-b border-[var(--line)] px-6 py-4">
        <div>
          <h2 class="text-base font-semibold text-[var(--ink)]">
            {{ msg.detail.title }}
          </h2>
          <p v-if="detail" class="mt-0.5 font-mono text-xs text-[var(--muted)]">{{ detail.id }}</p>
        </div>
        <button
          type="button"
          class="rounded-md p-1.5 text-[var(--muted)] hover:bg-[var(--bg)] hover:text-[var(--ink)]"
          :aria-label="msg.detail.closeAria"
          @click="emit('close')"
        >
          <X class="h-4 w-4" />
        </button>
      </div>

      <!-- 主体内容 -->
      <div class="flex-1 space-y-4 overflow-y-auto px-6 py-5 text-xs">
        <div v-if="loading && !detail" class="py-10 text-center text-[var(--muted)]">
          Loading…
        </div>

        <p v-else-if="!detail && actionError" role="alert" class="text-[var(--danger)]">{{ actionError.message }}</p>
        <template v-else-if="detail">
          <section v-if="detail.id === LOCAL_PARAKEET_ID && !detail.localStartupAllowed && (isInstalled || detail.localParakeetEnabled)" class="space-y-2 rounded-lg bg-[var(--accent-light)] p-3">
            <h3 class="text-sm font-semibold">{{ msg.detail.localTitle }}</h3>
            <p>{{ externalOwnership ? msg.detail.localExternal : msg.detail.localHint }}</p>
            <button v-if="managed" type="button" class="v-btn v-btn-secondary" data-testid="parakeet-toggle"
              :disabled="busy || loading || confirmDeleteOpen"
              @click="emit('local-parakeet', !detail.localParakeetEnabled)">
              {{ detail.localParakeetEnabled ? msg.detail.localOff : msg.detail.localOn }}
            </button>
          </section>
          <section v-if="isKws" data-testid="kws-independent-notice" class="space-y-2 rounded-lg bg-[var(--accent-light)] p-3 text-[var(--ink)]">
            <p>{{ msg.kws.independentNote }}</p>
            <div class="flex flex-wrap items-center gap-2">
              <a
                href="#/dictation?focus=voice"
                data-testid="detail-voice-control-link"
                @click="emit('close')"
                class="v-btn v-btn-secondary px-3 py-1.5 text-xs"
                :aria-label="msg.kws.openVoiceControlAria"
              >
                {{ msg.actions.openVoiceControl }}
              </a>
              <button
                type="button"
                class="v-btn v-btn-secondary px-3 py-1.5 text-xs"
                :disabled="loading || busy || isDownloading"
                :aria-label="msg.table.verifyAria.replace('{id}', detail.id)"
                data-testid="detail-verify-btn"
                @click="emit('verify', detail.id)"
              >
                <RotateCcw class="h-3.5 w-3.5" :class="{ 'animate-spin': loading }" />
                {{ loading ? msg.actions.verifying : msg.actions.verify }}
              </button>
            </div>
          </section>
          <section v-if="isDamaged" data-testid="kws-damaged-notice" class="flex items-start gap-2 rounded-lg border border-[var(--danger-line)] bg-[var(--danger-light)] p-3 text-[var(--danger)]">
            <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" />
            <span>{{ msg.kws.damagedHint }}</span>
          </section>
          <!-- 失败与错误提示 (UI15c) -->
          <div
            v-if="actionError || (isFailed && !isDamaged && (!isKws || detail.wakeReason === 'download'))"
            role="alert" data-testid="detail-error-box"
            class="rounded-lg border border-[var(--danger-line)] bg-[var(--danger-light)] p-3.5 text-[var(--danger)]"
          >
            <div class="flex items-start gap-2">
              <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" />
              <div class="flex-1">
                <div class="font-medium">{{ msg.detail.progressFailed }}</div>
                <div class="mt-1 text-xs">
                  {{ actionError?.message || effectiveProgress?.error?.message || kwsReasonText }}
                </div>
              </div>
            </div>
          </div>
          <!-- 元数据网格 -->
          <div class="grid grid-cols-1 gap-3 rounded-lg border border-[var(--line)] bg-[var(--bg)]/60 p-4 sm:grid-cols-2">
            <div>
              <span class="text-[var(--muted)]">{{ msg.detail.version }}</span>
              <div class="mt-0.5 font-mono font-medium text-[var(--ink)]">{{ detail.version || msg.overview.unknown }}</div>
            </div>
            <div>
              <span class="text-[var(--muted)]">{{ msg.detail.provider }}</span>
              <div class="mt-0.5 font-medium text-[var(--ink)]">{{ detail.provider || msg.overview.unknown }}</div>
            </div>
            <div>
              <span class="text-[var(--muted)]">{{ msg.detail.task }}</span>
              <div class="mt-0.5 uppercase font-medium text-[var(--ink)]">{{ detail.task }}</div>
            </div>
            <div>
              <span class="text-[var(--muted)]">{{ msg.detail.formatQuant }}</span>
              <div class="mt-0.5 font-mono text-[var(--ink)]">
                {{ detail.format || msg.overview.unknown }} / {{ detail.quantization || msg.overview.unknown }}
              </div>
            </div>
            <div>
              <span class="text-[var(--muted)]">{{ msg.detail.license }}</span>
              <div class="mt-0.5 flex items-center gap-1 font-medium text-[var(--ink)]">
                <span>{{ detail.license || 'unknown' }}</span>
                <a
                  v-if="detail.licenseUrl"
                  :href="detail.licenseUrl"
                  target="_blank"
                  rel="noreferrer"
                  class="text-[var(--accent)] hover:underline"
                >
                  <ExternalLink class="h-3 w-3" />
                </a>
              </div>
            </div>
            <div>
              <span class="text-[var(--muted)]">{{ msg.detail.commercialUse }}</span>
              <div class="mt-0.5 font-medium text-[var(--ink)]">
                {{ detail.commercialUse }} ({{ detail.redistribution }})
              </div>
            </div>
            <div data-testid="detail-archive-size">
              <span class="text-[var(--muted)]">{{ msg.detail.archiveSize }}</span>
              <div class="mt-0.5 tabular-nums font-medium text-[var(--ink)]">{{ formatBytes(detail.archiveSizeBytes) }}</div>
            </div>
            <div v-if="detail.localPath" class="sm:col-span-2">
              <span class="text-[var(--muted)]">{{ msg.detail.localPath }}</span>
              <div class="mt-0.5 break-all font-mono text-xs text-[var(--ink)]">
                {{ detail.localPath }} ({{ formatBytes(detail.diskSizeBytes) }})
              </div>
            </div>
            <div
              v-if="hasAnyUrlSection"
              class="space-y-2.5 sm:col-span-2"
              data-testid="detail-source-download-section"
            >
              <p v-if="copyFailed" role="status" class="text-xs text-[var(--muted)]">{{ msg.detail.copyFailed }}</p>
              <div v-if="urlMetadata.downloadUrl" data-testid="detail-download-url">
                <span class="text-[var(--muted)]">{{ msg.detail.downloadUrl }}</span>
                <div class="mt-0.5 flex items-start gap-2">
                  <div class="min-w-0 flex-1 break-all select-all font-mono text-xs text-[var(--ink)]">{{ urlMetadata.downloadUrl }}</div>
                  <button
                    type="button"
                    class="shrink-0 rounded p-1 text-[var(--muted)] hover:bg-[var(--card)] hover:text-[var(--ink)]"
                    :aria-label="msg.detail.copyUrlAria.replace('{label}', msg.detail.downloadUrl)"
                    :title="copiedKey === 'download' ? msg.detail.copiedUrl : msg.detail.copyUrlAria.replace('{label}', msg.detail.downloadUrl)"
                    data-testid="copy-download-url-btn"
                    @click="copyUrl(urlMetadata.downloadUrl, 'download')"
                  >
                    <Check v-if="copiedKey === 'download'" class="h-3.5 w-3.5 text-[var(--green)]" />
                    <Copy v-else class="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
              <div v-else-if="urlMetadata.sourceUrl" data-testid="detail-download-url-empty">
                <span class="text-[var(--muted)]">{{ msg.detail.downloadUrl }}</span>
                <div class="mt-0.5 text-xs text-[var(--muted)]">{{ msg.detail.noDownloadUrl }}</div>
              </div>

              <div v-if="urlMetadata.companions.length" data-testid="detail-download-companions">
                <span class="text-[var(--muted)]">{{ msg.detail.downloadCompanions }}</span>
                <ul class="mt-1 space-y-1.5">
                  <li
                    v-for="(item, idx) in urlMetadata.companions"
                    :key="`${item.relativePath}:${item.url}`"
                    class="rounded border border-[var(--line)] bg-[var(--card)]/70 px-2.5 py-1.5"
                    :data-testid="`detail-companion-item-${idx}`"
                  >
                    <div class="break-all font-mono text-xs font-medium text-[var(--ink)]">{{ item.relativePath }}</div>
                    <div class="mt-0.5 flex items-start gap-2">
                      <div class="min-w-0 flex-1 break-all select-all font-mono text-xs text-[var(--muted)]">{{ item.url }}</div>
                      <button
                        type="button"
                        class="shrink-0 rounded p-1 text-[var(--muted)] hover:bg-[var(--bg)] hover:text-[var(--ink)]"
                        :aria-label="msg.detail.copyUrlAria.replace('{label}', item.relativePath || msg.detail.downloadCompanions)"
                        :title="copiedKey === `companion-${idx}` ? msg.detail.copiedUrl : msg.detail.copyUrlAria.replace('{label}', item.relativePath || msg.detail.downloadCompanions)"
                        :data-testid="`copy-companion-url-btn-${idx}`"
                        @click="copyUrl(item.url, `companion-${idx}`)"
                      >
                        <Check v-if="copiedKey === `companion-${idx}`" class="h-3.5 w-3.5 text-[var(--green)]" />
                        <Copy v-else class="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </li>
                </ul>
              </div>

              <div v-if="urlMetadata.sourceUrl" data-testid="detail-source-url">
                <span class="text-[var(--muted)]">{{ msg.detail.sourceUrl }}</span>
                <div class="mt-0.5 flex items-start gap-2">
                  <div class="min-w-0 flex-1 break-all select-all font-mono text-xs text-[var(--muted)]">{{ urlMetadata.sourceUrl }}</div>
                  <button
                    type="button"
                    class="shrink-0 rounded p-1 text-[var(--muted)] hover:bg-[var(--card)] hover:text-[var(--ink)]"
                    :aria-label="msg.detail.copyUrlAria.replace('{label}', msg.detail.sourceUrl)"
                    :title="copiedKey === 'source' ? msg.detail.copiedUrl : msg.detail.copyUrlAria.replace('{label}', msg.detail.sourceUrl)"
                    data-testid="copy-source-url-btn"
                    @click="copyUrl(urlMetadata.sourceUrl, 'source')"
                  >
                    <Check v-if="copiedKey === 'source'" class="h-3.5 w-3.5 text-[var(--green)]" />
                    <Copy v-else class="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            </div>
            <div v-if="detail.nativeCompat?.length" class="sm:col-span-2">
              <span class="text-[var(--muted)]">{{ msg.detail.compat }}</span>
              <div class="mt-0.5 font-mono text-[var(--ink)]">{{ detail.nativeCompat.join(', ') }}</div>
            </div>
            <div class="sm:col-span-2" data-testid="detail-sha256">
              <span class="text-[var(--muted)]">{{ msg.detail.sha256 }}</span>
              <div class="mt-0.5 break-all select-all font-mono text-xs text-[var(--muted)]">{{ detail.sha256 || msg.overview.unknown }}</div>
            </div>
            <div v-if="isKws">
              <span class="text-[var(--muted)]">{{ msg.kws.statusLabel }}</span>
              <div class="mt-0.5 font-medium text-[var(--ink)]" data-testid="detail-wake-phase">
                {{ kwsPhaseText }}
                <span v-if="kwsReasonText" class="ml-1 font-normal text-[var(--muted)]">· {{ kwsReasonText }}</span>
              </div>
            </div>
            <div v-if="isKws && detail.integrity">
              <span class="text-[var(--muted)]">{{ msg.kws.integrityLabel }}</span>
              <div
                class="mt-0.5 font-medium"
                :class="
                  detail.integrity === 'valid'
                    ? 'text-[var(--green)]'
                    : detail.integrity === 'damaged'
                      ? 'text-[var(--danger)]'
                      : 'text-[var(--muted)]'
                "
                data-testid="detail-integrity"
              >
                {{ integrityText }}
              </div>
            </div>
          </div>

          <!-- 未验证 / 商用警示 -->
          <div
            v-if="detail.verification !== 'verified'"
            class="flex items-start gap-2 rounded-lg border border-[var(--warn-line)] bg-[var(--warn-light)] p-3 text-[var(--warn)]"
          >
            <ShieldAlert class="mt-0.5 h-4 w-4 shrink-0" />
            <span>{{ isKws ? msg.kws.licenseHint : msg.detail.unverifiedWarningText }}</span>
          </div>

          <div
            v-if="detail.commercialWarning"
            class="flex items-start gap-2 rounded-lg border border-[var(--warn-line)] bg-[var(--warn-light)] p-3 text-[var(--warn)]"
          >
            <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" />
            <span>{{ msg.detail.commercialWarningText.replace('{value}', detail.commercialUse || 'unknown') }}</span>
          </div>

          <!-- Lease 保护提示 -->
          <div
            v-if="!isKws && detail.leaseProtected"
            data-testid="lease-protected-notice"
            class="flex items-start gap-2 rounded-lg border border-[var(--warn-line)] bg-[var(--warn-light)] p-3 text-[var(--warn)]"
          >
            <Lock class="mt-0.5 h-4 w-4 shrink-0" />
            <span>{{ msg.detail.leaseProtectedNotice.replace('{count}', String(detail.refCount)) }}</span>
          </div>

          <!-- KWS 启用中 / 安装中防误删提示 -->
          <div
            v-if="isKws && detail.wakeEnabled"
            data-testid="kws-enabled-delete-notice"
            class="flex items-start gap-2 rounded-lg border border-[var(--warn-line)] bg-[var(--warn-light)] p-3 text-[var(--warn)]"
          >
            <Lock class="mt-0.5 h-4 w-4 shrink-0" />
            <span>{{ msg.kws.enabledDeleteNotice }}</span>
          </div>
          <div
            v-else-if="isKws && isDownloading"
            data-testid="kws-installing-delete-notice"
            class="flex items-start gap-2 rounded-lg border border-[var(--warn-line)] bg-[var(--warn-light)] p-3 text-[var(--warn)]"
          >
            <Lock class="mt-0.5 h-4 w-4 shrink-0" />
            <span>{{ msg.kws.installingDeleteNotice }}</span>
          </div>

          <!-- 外部服务删除提示 -->
          <div
            v-if="externalOwnership && isInstalled"
            class="flex items-start gap-2 rounded-lg border border-[var(--line)] bg-[var(--bg)] p-3 text-[var(--muted)]"
          >
            <Lock class="mt-0.5 h-4 w-4 shrink-0" />
            <span>{{ msg.detail.externalDeleteNotice }}</span>
          </div>

          <p v-if="!isKws" class="rounded-lg border border-[var(--line)] bg-[var(--bg)]/60 p-3 text-[var(--muted)]">
            {{ msg.detail.releaseVsDeleteNote }}
          </p>

          <!-- 下载不定进度 (UI15b) -->
          <div
            v-if="isDownloading"
            data-testid="download-progress-box"
            class="rounded-lg border border-[var(--accent-line)] bg-[var(--accent-light)] p-3.5"
          >
            <div class="flex items-center justify-between text-[var(--accent)]">
              <span class="font-medium">
                {{
                  effectiveProgress?.stage === 'verifying'
                    ? msg.detail.progressVerifying
                    : isKws
                      ? msg.kws.phases.installing + (wakePercent == null ? '…' : ' ' + wakePercent + '%')
                      : msg.detail.progressIndeterminate
                }}
              </span>
              <button
                type="button"
                class="v-btn v-btn-secondary px-2 py-1 text-xs"
                :disabled="busy"
                :aria-label="msg.table.cancelAria.replace('{id}', detail.id)"
                data-testid="dialog-cancel-install-btn"
                @click="emit('cancel-install', detail.id)"
              >
                {{ msg.actions.cancel }}
              </button>
            </div>
            <div class="mt-2 h-2 w-full overflow-hidden rounded-full bg-white/80">
              <div v-if="wakePercent != null" class="h-full rounded-full bg-[var(--accent)]" :style="{ width: wakePercent + '%' }" />
              <div v-else class="h-full w-2/5 animate-pulse rounded-full bg-[var(--accent)]" />
            </div>
          </div>



          <!-- 未安装或损坏时：无可下载 URL 提示 或 许可确认门禁 -->
          <div
            v-if="(!isInstalled || isDamaged) && !isDownloading && detail.downloadable === false && !(isKws && detail.wakeEnabled)"
            data-testid="not-downloadable-notice"
            class="rounded-lg border border-[var(--warn-line)] bg-[var(--warn-light)] p-3.5 text-[var(--warn)]"
          >
            <template v-if="isKws && externalOwnership">{{ msg.kws.externalNotice }}</template>
            <template v-else-if="managed && !isKws && detail.verification === 'unverified' && detail.downloadUrl">{{ msg.detail.policyNotice }}</template>
            <template v-else>{{ msg.detail.notDownloadableNotice }}</template>
          </div>
          <div
            v-else-if="(!isInstalled || isDamaged) && !isDownloading && (!isKws || detail.requiresLicenseConfirm)"
            class="rounded-lg border border-[var(--line)] p-3.5"
          >
            <div class="font-medium text-[var(--ink)]">{{ msg.detail.licenseSectionTitle }}</div>
            <label class="mt-2 flex cursor-pointer items-start gap-2 text-[var(--ink)]">
              <input
                type="checkbox"
                class="mt-0.5 h-3.5 w-3.5 rounded border-[var(--line)] text-[var(--accent)]"
                :checked="acceptedLicense"
                data-testid="accept-license-checkbox"
                @change="
                  emit('update:accepted-license', ($event.target as HTMLInputElement).checked);
                  localLicenseWarning = ''
                "
              />
              <span>{{ msg.detail.acceptLicensePrefix }} {{ detail.license || 'unknown' }}</span>
            </label>
            <p v-if="localLicenseWarning" class="mt-1.5 text-xs text-[var(--danger)]">
              {{ localLicenseWarning }}
            </p>
          </div>

          <!-- 文件清单 -->
          <div>
            <h3 class="mb-2 flex items-center gap-1.5 font-medium text-[var(--ink)]">
              <FileCheck2 class="h-3.5 w-3.5 text-[var(--muted)]" />
              {{ msg.detail.filesTitle }} ({{ formatBytes(detail.totalFileBytes) }})
            </h3>
            <div
              v-if="!detail.files?.length"
              class="rounded-lg border border-[var(--line)] px-3 py-2.5 text-[var(--muted)]"
            >
              {{ msg.detail.noFiles }}
            </div>
            <div v-else class="max-h-36 overflow-y-auto rounded-lg border border-[var(--line)] divide-y divide-[var(--line)]">
              <div
                v-for="f in detail.files"
                :key="f.relativePath"
                class="flex items-center justify-between gap-3 px-3 py-2"
              >
                <span class="truncate font-mono text-xs text-[var(--ink)]">{{ f.relativePath }}</span>
                <span class="shrink-0 tabular-nums text-xs text-[var(--muted)]">{{ formatBytes(f.size) }}</span>
              </div>
            </div>
          </div>

          <!-- 删除二次确认框：展示冻结快照，刷新不得替换确认目标 -->
          <div
            v-if="confirmDeleteOpen && deleteSnapshot"
            data-testid="delete-confirm-box"
            class="rounded-lg border border-[var(--danger-line)] bg-[var(--danger-light)] p-3.5"
          >
            <div class="font-semibold text-[var(--danger)]">{{ msg.detail.confirmDeleteTitle }}</div>
            <p class="mt-1 text-xs text-[var(--ink)]">{{ msg.detail.confirmDeleteDesc }}</p>
            <dl class="mt-2 space-y-1 text-xs text-[var(--ink)]">
              <div>{{ msg.detail.confirmDeleteModel.replace('{value}', deleteSnapshot.id) }}</div>
              <div>
                {{
                  msg.detail.confirmDeleteVersion.replace(
                    '{value}',
                    deleteSnapshot.version || msg.overview.unknown
                  )
                }}
              </div>
              <div>
                {{
                  msg.detail.confirmDeleteSize.replace(
                    '{value}',
                    deleteSnapshot.spaceBytes > 0
                      ? formatBytes(deleteSnapshot.spaceBytes)
                      : msg.overview.unknown
                  )
                }}
              </div>
              <div>{{ msg.detail.confirmDeleteAbility.replace('{value}', snapshotAbilityLabel) }}</div>
            </dl>
            <div class="mt-3 flex flex-wrap gap-2">
              <button
                type="button"
                class="v-btn v-btn-danger px-3 py-1.5 text-xs"
                :disabled="busy || deletePending || (detail.id === deleteSnapshot.id && detail.leaseProtected) || (isKws && !canDeleteWake)"
                data-testid="confirm-delete-btn"
                @click="handleDeleteConfirm"
              >
                {{ deletePending ? msg.detail.deletingBtn : msg.detail.confirmDeleteBtn }}
              </button>
              <button
                type="button"
                class="v-btn v-btn-secondary px-3 py-1.5 text-xs"
                :disabled="deletePending || busy"
                data-testid="cancel-delete-btn"
                @click="cancelDeleteConfirm"
              >
                {{ msg.detail.cancelDeleteBtn }}
              </button>
            </div>
          </div>
        </template>
      </div>

      <!-- 底部操作栏 -->
      <div
        v-if="detail"
        class="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--line)] bg-[var(--bg)]/50 px-6 py-3.5"
      >
        <div class="flex items-center gap-2">
          <button
            v-if="isInstalled || isDamaged"
            type="button"
            class="v-btn v-btn-danger px-3 py-1.5 text-xs"
            :disabled="
              busy ||
              deletePending ||
              confirmDeleteOpen ||
              detail.leaseProtected ||
              externalOwnership ||
              !detail.canDelete ||
              (isKws && !canDeleteWake)
            "
            :aria-label="msg.detail.deleteAria.replace('{id}', detail.id)"
            data-testid="dialog-delete-btn"
            @click="openDeleteConfirm"
          >
            <Trash2 class="h-3.5 w-3.5" />
            {{ msg.actions.delete }}
          </button>
        </div>

        <div class="flex items-center gap-2">
          <button
            v-if="isDamaged && !isDownloading && detail.downloadable !== false && !(isKws && externalOwnership)"
            type="button"
            class="v-btn v-btn-primary px-3.5 py-1.5 text-xs"
            :disabled="busy"
            :aria-label="msg.table.repairAria.replace('{id}', detail.id)"
            data-testid="dialog-repair-btn"
            @click="handleInstallClick"
          >
            <RotateCcw class="h-3.5 w-3.5" />
            {{ msg.actions.repair }}
          </button>

          <button
            v-else-if="!isInstalled && !isDownloading && detail.downloadable !== false && !(isKws && externalOwnership)"
            type="button"
            class="v-btn v-btn-primary px-3.5 py-1.5 text-xs"
            :disabled="busy"
            :aria-label="
              (isFailed ? msg.table.retryAria : msg.table.installAria).replace('{id}', detail.id)
            "
            data-testid="dialog-install-btn"
            @click="handleInstallClick"
          >
            <RotateCcw v-if="isFailed" class="h-3.5 w-3.5" />
            <Download v-else class="h-3.5 w-3.5" />
            {{ isFailed ? msg.actions.retry : msg.actions.install }}
          </button>

          <button
            v-if="!isKws && detail.canLoad && (detail.id !== LOCAL_PARAKEET_ID || externalOwnership || detail.localStartupAllowed || detail.localParakeetEnabled)"
            type="button"
            class="v-btn v-btn-primary px-3.5 py-1.5 text-xs"
            :disabled="busy"
            :aria-label="msg.table.loadAria.replace('{id}', detail.id)"
            data-testid="dialog-load-btn"
            @click="emit('load', detail.id)"
          >
            <Play class="h-3.5 w-3.5" />
            {{ msg.actions.load }}
          </button>

          <button
            v-if="!isKws && isLoaded"
            type="button"
            class="v-btn v-btn-secondary px-3.5 py-1.5 text-xs"
            :disabled="busy || detail.leaseProtected"
            :aria-label="msg.detail.unloadAria.replace('{id}', detail.id)"
            data-testid="dialog-unload-btn"
            @click="emit('unload', detail.id)"
          >
            <Square class="h-3.5 w-3.5" />
            {{ msg.actions.unload }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
