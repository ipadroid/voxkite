<script setup lang="ts">
import { LOCAL_PARAKEET_ID } from '@/types/models'
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AlertTriangle,
  CheckCircle2,
  Ellipsis, AudioLines, Activity, Mic, Network, Volume2, WandSparkles,
  Cpu,
  Download,
  Info,
  Loader2,
  Lock,
  Play,
  RotateCcw,
  Square,
  Star,
  X
} from 'lucide-vue-next'
import { modelsMessages } from '@/locales/models'
import type { AbilityGroup, ModelProgressEvent, ModelViewItem } from '@/types/models'

const props = defineProps<{
  models: ModelViewItem[]
  groupedModels: Record<AbilityGroup, ModelViewItem[]>
  advanced: boolean
  external?: boolean
  busyMap: Record<string, boolean>
  progressMap: Record<string, ModelProgressEvent>
}>()

const emit = defineEmits<{
  (e: 'open-detail', id: string): void
  (e: 'cancel-install', id: string): void
  (e: 'load', id: string): void
  (e: 'unload', id: string): void
  (e: 'toggle-autoload', id: string): void
}>()

const { locale } = useI18n()
const msg = computed(() => (locale.value === 'en' ? modelsMessages.en : modelsMessages['zh-CN']))

const symbols = { asr_vad: AudioLines, tts: Volume2, text: WandSparkles, embedding: Network, kws: Mic }
function isKws(item: ModelViewItem): boolean {
  return item.abilityGroup === 'kws' || item.task === 'kws'
}
function isDamaged(item: ModelViewItem): boolean {
  return isKws(item) && item.integrity === 'damaged'
}
function destination(item: ModelViewItem) {
  if (item.task === 'vad') return undefined
  if (item.task === 'punctuation') return '#/asr'
  // This is a route, not a change to model preferences.
  return ({
    asr_vad: '#/asr',
    text: '#/text',
    tts: '#/tts',
    embedding: '#/developer?tab=embedding',
    kws: '#/dictation?focus=voice'
  })[item.abilityGroup]
}

function getProgress(item: ModelViewItem): ModelProgressEvent | undefined {
  return props.progressMap[item.id] ?? item.activeOperation
}

function isDownloading(item: ModelViewItem): boolean {
  const stage = getProgress(item)?.stage
  return stage === 'queued' || stage === 'downloading' || stage === 'verifying'
}

function isLoaded(item: ModelViewItem): boolean {
  const s = (item.state || '').toUpperCase()
  return s === 'READY' || s === 'LOADED'
}

function isLoadingOrDownloading(item: ModelViewItem): boolean {
  const stage = getProgress(item)?.stage
  const s = (item.state || '').toUpperCase()
  return isDownloading(item) || s === 'LOADING' || stage === 'loading' || Boolean(props.busyMap[item.id])
}

function isDownloadedOnly(item: ModelViewItem): boolean {
  const s = (item.state || '').toUpperCase()
  return s === 'INSTALLED' || s === 'VERIFIED'
}

function isFailed(item: ModelViewItem): boolean {
  if (isKws(item) && (item.integrity === 'damaged' || item.wakePhase === 'error')) return true
  return getProgress(item)?.stage === 'failed' || item.state === 'FAILED' || item.state === 'failed'
}

function isInstalled(item: ModelViewItem): boolean {
  if (isKws(item)) return item.integrity === 'valid'
  return item.installedOnDisk || item.state !== 'ABSENT' && item.state !== 'not_installed' && item.state !== 'unknown' && item.state !== ''
}

function stateLabel(item: ModelViewItem): string {
  const prog = getProgress(item)
  if (prog && (prog.stage === 'queued' || prog.stage === 'downloading' || prog.stage === 'verifying' || prog.stage === 'failed' || prog.stage === 'loading')) {
    return (msg.value.states as Record<string, string>)[prog.stage] ?? prog.stage
  }
  if (isKws(item) && item.wakePhase) {
    return (msg.value.kws.phases as Record<string, string>)[item.wakePhase] ?? item.wakePhase
  }
  if (item.leaseProtected && isLoaded(item)) return locale.value === 'en' ? 'In use' : '使用中'
  if (!item.state) return msg.value.overview.unknown
  return (msg.value.states as Record<string, string>)[item.state] ?? item.state
}

function integrityLabel(item: ModelViewItem): string {
  if (!item.integrity) return ''
  if (item.integrity === 'valid') return msg.value.kws.validBadge
  if (item.integrity === 'damaged') return msg.value.kws.damagedBadge
  return msg.value.kws.missingBadge
}

function integrityToneClass(item: ModelViewItem): string {
  if (item.integrity === 'valid') return 'bg-[var(--green-light)] text-[var(--green)]'
  if (item.integrity === 'damaged') return 'bg-[var(--danger-light)] text-[var(--danger)]'
  return 'bg-[var(--bg)] text-[var(--muted)]'
}

function wakeReasonText(item: ModelViewItem): string {
  if (!isKws(item) || !item.wakeReason) return ''
  return (msg.value.kws.reasons as Record<string, string>)[item.wakeReason] ?? item.wakeReason
}

function stateToneClass(item: ModelViewItem): string {
  if (isFailed(item)) {
    return 'bg-[var(--danger-light)] text-[var(--danger)] border-[var(--danger-line)]'
  }
  if (isLoadingOrDownloading(item) || (isKws(item) && (item.wakePhase === 'starting' || item.wakePhase === 'installing'))) {
    return 'bg-[var(--accent-light)] text-[var(--accent)] border-[var(--accent-line)]'
  }
  if (isLoaded(item) || (isKws(item) && item.wakePhase === 'listening')) {
    return 'bg-[var(--green-light)] text-[var(--green)] border-[var(--green)]/40 font-semibold'
  }
  if (isDownloadedOnly(item) || (isKws(item) && item.wakePhase === 'paused')) {
    return 'bg-[var(--accent-light)] text-[var(--accent)] border-[var(--accent-line)]'
  }
  return 'bg-[var(--bg)] text-[var(--muted)] border-[var(--line)]'
}

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return msg.value.overview.unknown
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

function abilityLabel(item: ModelViewItem): string {
  const tabs = msg.value.tabs as Record<string, string>
  return tabs[item.abilityGroup] ?? item.task ?? msg.value.overview.unknown
}

function sizeText(item: ModelViewItem): string {
  return formatBytes(item.installedOnDisk && item.diskSizeBytes > 0 ? item.diskSizeBytes : item.archiveSizeBytes)
}

// 紧凑行只保留一个主操作，其余次要操作收进「更多」面板（DOM 保留以兼容原有测试）
type PrimaryAction = 'cancel' | 'install' | 'repair' | 'load' | 'voice' | 'none'

function closeMenu(event: KeyboardEvent) {
  const menu = event.currentTarget as HTMLDetailsElement
  menu.open = false
  menu.querySelector('summary')?.focus()
}

function needsConsent(item: ModelViewItem) {
  return item.id === LOCAL_PARAKEET_ID && !props.external && !item.localStartupAllowed && !item.localParakeetEnabled
}

function primaryAction(item: ModelViewItem): PrimaryAction {
  if (isDownloading(item)) return 'cancel'
  if (isKws(item)) {
    if (isDamaged(item) && item.downloadable && !props.external) return 'repair'
    if ((!isInstalled(item) || (isFailed(item) && !item.installedOnDisk)) && item.downloadable && !props.external) return 'install'
    if (isInstalled(item)) return 'voice'
    return 'none'
  }
  if (isLoaded(item)) return 'none'
  if ((!isInstalled(item) || isFailed(item) && !item.installedOnDisk) && item.downloadable) return 'install'
  if (item.canLoad && !needsConsent(item)) return 'load'
  return 'none'
}
</script>

<template>
  <!-- 紧凑模型列表：模型名+能力、状态+大小、单主操作+详情/更多；次要信息进详情与更多面板 -->
  <div class="v-card" data-testid="models-catalog-table">
    <div v-if="models.length === 0" class="p-8 text-center text-xs text-[var(--muted)]">
      {{ msg.table.emptyFiltered }}
    </div>
    <div v-if="models.length" class="model-grid headings" aria-hidden="true">
      <span>{{ msg.table.model }}</span><span>{{ msg.table.ability }}</span><span>{{ msg.table.diskSize }}</span>
      <span>{{ msg.table.status }}</span><span class="text-right">{{ msg.table.actions }}</span>
    </div>
    <ul v-if="models.length" class="divide-y divide-[var(--line)]">
      <li
        v-for="item in models"
        :key="item.id"
        class="px-4 py-3 hover:bg-[var(--bg)]/40"
        :data-testid="`model-row-${item.id}`"
      >
        <div class="model-grid">
          <div class="model-id">
            <span aria-hidden="true" class="model-symbol" :class="item.abilityGroup">
              <component :is="item.task === 'vad' ? Activity : symbols[item.abilityGroup] || Cpu" :size="19"/>
            </span>
            <div>
              <button type="button" class="model-name" @click="emit('open-detail',item.id)"
                :title="msg.table.detailsAria.replace('{id}',item.id)">{{ item.id }}</button>
              <div class="flex flex-wrap items-center gap-1">
              <span
                v-if="item.defaultForAbility"
                class="inline-flex shrink-0 items-center whitespace-nowrap rounded-full bg-[var(--accent-light)] px-2 py-0.5 text-xs font-medium text-[var(--accent)]"
              >
                {{ msg.table.defaultBadge }}
              </span>
              <span
                v-if="!isKws(item) && item.verification !== 'verified'"
                class="inline-flex shrink-0 items-center whitespace-nowrap rounded-full bg-[var(--warn-light)] px-2 py-0.5 text-xs font-medium text-[var(--warn)]"
              >
                {{ msg.table.unverifiedBadge }}
              </span>
              <span
                v-if="item.commercialWarning"
                class="inline-flex shrink-0 items-center whitespace-nowrap rounded-full bg-[var(--warn-light)] px-2 py-0.5 text-xs font-medium text-[var(--warn)]"
              >
                {{ msg.table.commercialWarnBadge }}
              </span>
            </div>
            </div>
          </div>
          <span>{{
            item.task === 'vad'
              ? (locale === 'en' ? 'Voice detection' : '语音检测')
              : item.task === 'punctuation'
                ? (locale === 'en' ? 'Caption punctuation' : '字幕标点')
                : abilityLabel(item)
          }}</span>
              <span :data-testid="`model-size-${item.id}`" class="whitespace-nowrap tabular-nums">{{
                sizeText(item)
              }}</span>
          <div class="state">
              <span
                :data-testid="`model-state-badge-${item.id}`"
                class="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-full border px-2.5 py-0.5 text-xs font-medium"
                :class="stateToneClass(item)"
                :title="wakeReasonText(item) || undefined"
              >
                <Loader2 v-if="isLoadingOrDownloading(item) || (isKws(item) && (item.wakePhase === 'starting' || item.wakePhase === 'installing'))" class="h-3 w-3 shrink-0 animate-spin" />
                <span
                  v-else-if="isLoaded(item) || (isKws(item) && item.wakePhase === 'listening')"
                  :data-testid="`loaded-dot-${item.id}`"
                  class="h-1.5 w-1.5 shrink-0 rounded-full bg-[var(--green)]"
                  aria-hidden="true"
                />
                <CheckCircle2 v-else-if="isDownloadedOnly(item)" class="h-3 w-3 shrink-0" />
                <AlertTriangle v-else-if="isFailed(item)" class="h-3 w-3 shrink-0" />
                {{ stateLabel(item) }}
              </span>
              <span
                v-if="isKws(item) && item.integrity"
                :data-testid="`model-integrity-${item.id}`"
                class="inline-flex shrink-0 items-center whitespace-nowrap rounded-full px-2 py-0.5 text-xs font-medium"
                :class="integrityToneClass(item)"
              >
                {{ integrityLabel(item) }}
              </span>
              <span
                v-if="item.leaseProtected && !isKws(item)"
                class="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-full bg-[var(--warn-light)] px-2 py-0.5 text-xs font-medium text-[var(--warn)]"
              >
                <Lock class="h-3 w-3 shrink-0" />
                {{ msg.table.leaseBadge.replace('{count}', String(item.refCount)) }}
              </span>
              <span v-if="isDownloading(item)" class="h-1 w-20 shrink-0 overflow-hidden rounded-full bg-[var(--line)]">
                <span class="block h-full w-2/5 animate-pulse rounded-full bg-[var(--accent)]" />
              </span>
            </div>
          <div class="row-actions">
            <button
              v-if="primaryAction(item) === 'cancel'"
              type="button"
              class="v-btn v-btn-secondary whitespace-nowrap px-2 py-1 text-xs"
              :disabled="busyMap[item.id]"
              :aria-label="msg.table.cancelAria.replace('{id}', item.id)"
              @click="emit('cancel-install', item.id)"
            >
              <X class="h-3 w-3 shrink-0" />
              {{ msg.actions.cancel }}
            </button>
            <button
              v-else-if="primaryAction(item) === 'repair'"
              type="button"
              class="v-btn v-btn-primary whitespace-nowrap px-2 py-1 text-xs"
              :disabled="busyMap[item.id]"
              :aria-label="msg.table.repairAria.replace('{id}', item.id)"
              :data-testid="`install-btn-${item.id}`"
              @click="emit('open-detail', item.id)"
            >
              <RotateCcw class="h-3 w-3 shrink-0" />
              {{ msg.actions.repair }}
            </button>
            <button
              v-else-if="primaryAction(item) === 'install'"
              type="button"
              class="v-btn v-btn-primary whitespace-nowrap px-2 py-1 text-xs"
              :disabled="busyMap[item.id]"
              :aria-label="(isFailed(item) ? msg.table.retryAria : msg.table.installAria).replace('{id}', item.id)"
              :data-testid="`install-btn-${item.id}`"
              @click="emit('open-detail', item.id)"
            >
              <RotateCcw v-if="isFailed(item)" class="h-3 w-3 shrink-0" />
              <Download v-else class="h-3 w-3 shrink-0" />
              {{ isFailed(item) ? msg.actions.retry : msg.actions.install }}
            </button>
            <button
              v-else-if="primaryAction(item) === 'load'"
              type="button"
              class="v-btn v-btn-primary whitespace-nowrap px-2 py-1 text-xs"
              :disabled="busyMap[item.id]"
              :aria-label="msg.table.loadAria.replace('{id}', item.id)"
              :data-testid="`load-btn-${item.id}`"
              @click="emit('load', item.id)"
            >
              <Loader2 v-if="busyMap[item.id]" class="h-3 w-3 shrink-0 animate-spin" />
              <Play v-else class="h-3 w-3 shrink-0" />
              {{ busyMap[item.id] ? msg.actions.loading : msg.actions.load }}
            </button>
            <a
              v-else-if="primaryAction(item) === 'voice'"
              href="#/dictation?focus=voice"
              class="v-btn v-btn-secondary whitespace-nowrap px-2 py-1 text-xs"
              :aria-label="msg.kws.openVoiceControlAria"
              :data-testid="`voice-control-link-${item.id}`"
            >
              {{ msg.actions.openVoiceControl }}
            </a>
            <a v-else-if="isLoaded(item) && !isFailed(item) && destination(item)"
              :href="destination(item)" :title="abilityLabel(item)"
              class="v-btn v-btn-secondary">{{ locale === 'en' ? 'Open' : '去使用' }}</a>
            <button
              type="button"
              class="v-btn v-btn-secondary whitespace-nowrap px-2 py-1 text-xs"
              :aria-label="msg.table.detailsAria.replace('{id}', item.id)"
              :data-testid="`detail-btn-${item.id}`"
              @click="emit('open-detail', item.id)"
            >
              <Info class="h-3 w-3 shrink-0" />
              <span class="sr-only">{{ msg.actions.details }}</span>
            </button>

            <details class="relative" name="model-actions" @keydown.esc.prevent="closeMenu">
              <summary
                class="v-btn v-btn-secondary inline-flex cursor-pointer list-none items-center whitespace-nowrap px-2 py-1 text-xs [&::-webkit-details-marker]:hidden"
                :aria-label="msg.table.moreAria.replace('{id}', item.id)"
                :data-testid="`more-btn-${item.id}`"
              >
                <Ellipsis :size="18" aria-hidden="true" />
              </summary>
              <div
                class="absolute right-0 top-full z-20 mt-1.5 w-64 max-w-[80vw] rounded-lg border border-[var(--line)] bg-[var(--paper)] p-3 shadow-lg"
                :data-testid="`more-panel-${item.id}`"
              >
                <div class="space-y-1 text-xs text-[var(--muted)]">
                  <div class="break-words">
                    {{ msg.detail.task }}：{{ item.task ? item.task.toUpperCase() : msg.overview.unknown }} ·
                    {{ msg.table.refCount.replace('{count}', String(item.refCount)) }}
                  </div>
                  <div class="break-words" :title="item.license">
                    {{ msg.table.license }}：{{ item.license || 'unknown' }}
                    <span
                      v-if="item.verification === 'verified'"
                      class="ml-1 inline-flex whitespace-nowrap rounded-full bg-[var(--green-light)] px-2 py-0.5 font-medium text-[var(--green)]"
                    >
                      {{ msg.table.verifiedBadge }}
                    </span>
                  </div>
                  <div
                    v-if="advanced"
                    :data-testid="`tech-meta-${item.id}`"
                    class="flex flex-wrap items-center gap-1.5"
                  >
                    <span class="font-mono">{{ item.version || msg.overview.unknown }}</span>
                    <span class="inline-flex items-center gap-0.5">
                      <Cpu class="h-3 w-3 shrink-0" />
                      {{ item.provider || msg.overview.unknown }}
                    </span>
                    <span v-if="item.quantization">· {{ item.quantization }}</span>
                    <span v-if="item.format">· {{ item.format }}</span>
                    <span v-if="item.sourceCommit" class="font-mono">· {{ item.sourceCommit }}</span>
                    <span v-if="item.nativeCompat?.length" class="font-mono">{{
                      item.nativeCompat.join(', ')
                    }}</span>
                  </div>
                </div>
                <div class="mt-2 flex flex-col items-stretch gap-1.5">
                  <a
                    v-if="isKws(item)"
                    href="#/dictation?focus=voice"
                    class="v-btn v-btn-secondary w-full whitespace-nowrap px-2 py-1 text-xs"
                    :aria-label="msg.kws.openVoiceControlAria"
                  >
                    {{ msg.actions.openVoiceControl }}
                  </a>
                  <button
                    v-if="!isKws(item) && item.canLoad && !needsConsent(item) && primaryAction(item) !== 'load'"
                    type="button"
                    class="v-btn v-btn-secondary w-full whitespace-nowrap px-2 py-1 text-xs"
                    :disabled="busyMap[item.id]"
                    :aria-label="msg.table.loadAria.replace('{id}', item.id)"
                    :data-testid="`load-btn-${item.id}`"
                    @click="emit('load', item.id)"
                  >
                    <Loader2 v-if="busyMap[item.id]" class="h-3 w-3 shrink-0 animate-spin" />
                    <Play v-else class="h-3 w-3 shrink-0" />
                    {{ busyMap[item.id] ? msg.actions.loading : msg.actions.load }}
                  </button>
                  <button
                    v-if="!isKws(item) && (item.state === 'READY' || item.state === 'loaded')"
                    type="button"
                    class="v-btn v-btn-secondary w-full whitespace-nowrap px-2 py-1 text-xs"
                    :disabled="busyMap[item.id] || item.leaseProtected"
                    :title="item.leaseProtected ? msg.detail.leaseProtectedNotice.replace('{count}', String(item.refCount)) : ''"
                    :aria-label="msg.table.unloadAria.replace('{id}', item.id)"
                    :data-testid="`unload-btn-${item.id}`"
                    @click="emit('unload', item.id)"
                  >
                    <Square class="h-3 w-3 shrink-0" />
                    {{ msg.actions.unload }}
                  </button>
                  <button
                    v-if="!isKws(item) && isInstalled(item) && (!needsConsent(item) || item.autoLoad)"
                    type="button"
                    class="v-btn w-full whitespace-nowrap px-2 py-1 text-xs"
                    :class="
                      item.autoLoad
                        ? 'border border-[var(--accent-line)] bg-[var(--accent-light)] text-[var(--accent)]'
                        : 'v-btn-secondary'
                    "
                    :disabled="busyMap[item.id]"
                    :aria-label="msg.table.autoloadAria.replace('{id}', item.id)"
                    :data-testid="`autoload-btn-${item.id}`"
                    @click="emit('toggle-autoload', item.id)"
                  >
                    <Star class="h-3 w-3 shrink-0" :class="{ 'fill-current': item.autoLoad }" />
                    {{ item.autoLoad ? msg.actions.autoLoadOn : msg.actions.autoLoadOff }}
                  </button>
                </div>
              </div>
            </details>
          </div>
        </div>
      </li>
    </ul>
  </div>
</template>

<style scoped>
.model-grid { display:grid; align-items:center; grid-template-columns:minmax(0,1fr) 13% 10% 15% 22%; gap:12px;
  font-size:var(--text-aux); color:var(--muted); }
.headings { padding:13px 17px; border-radius:var(--radius-card) var(--radius-card) 0 0; background:var(--surface); border-bottom:1px solid var(--line); }
.model-id,.row-actions,.state { display:flex; gap:6px; align-items:center; flex-wrap:wrap; }
.model-id { gap:12px; flex-wrap:nowrap; }
.model-name { color:var(--ink); text-align:left; font-weight:570; font-size:.824rem; overflow-wrap:anywhere; }
.model-name:hover { color:var(--accent); }
.model-symbol { display:grid; place-items:center; flex:none; width:37px; height:37px; background:var(--accent-light); border-radius:11px; color:var(--accent); }
.model-symbol.tts { background:#9365ff1a; color:#9169eb; }
.model-symbol.text { background:#f88a471a; color:#e57635; }
.model-symbol.embedding { background:#1ab2c81c; color:#1aa5b6; }
.model-symbol.kws { background:var(--accent-light); color:var(--accent); }
.state > span { padding:0; background:none; border:0; flex-wrap:wrap; white-space:normal; }
.row-actions { justify-content:flex-end; }
.row-actions > :is(.v-btn,details>summary),.row-actions summary { font-size:var(--text-aux); padding:6px 9px; min-height:2rem; }
.row-actions :is([data-testid^=detail-btn-],summary) { width:26px; box-shadow:none; color:var(--muted); border:0; }
.row-actions :is([data-testid^=detail-btn-],summary) svg { width:16px; height:16px; }
.row-actions > [data-testid^=install-btn] { background:var(--accent-light); color:var(--accent); }
@container (max-width:52rem) {
  .model-grid { grid-template-columns:minmax(0,1fr) minmax(6rem,auto) minmax(0,33%); gap:5px 10px; }
  .model-id { grid-column:1/3; }
  .model-grid > :nth-child(3) { grid-row:2; grid-column:2; }
  .model-grid > :nth-child(2) { grid-row:2; grid-column:1; }
  .row-actions { grid-area:2/3; }
  .state { grid-area:1/3; justify-content:flex-end; }
  .headings { display:none; }
}
</style>
