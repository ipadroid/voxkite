<script setup lang="ts">
import { LOCAL_PARAKEET_ID } from '@/types/models'
import { computed, onMounted, onUnmounted, ref, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AlertTriangle,
  ChevronDown,
  Cpu,
  FolderOpen,
  HardDrive,
  Info,
  Layers,
  Mic,
  Network,
  RefreshCw,
  RotateCcw,
  Sparkles,
  Trash2,
  Volume2
} from 'lucide-vue-next'
import SpeechKit from '@/components/SpeechKit.vue'
import ModelImport from '@/components/ModelImport.vue'
import ModelCatalog from '@/components/ModelCatalog.vue'
import PageHeader from '@/components/PageHeader.vue'
import StatusIndicator from '@/components/StatusIndicator.vue'
import SectionTabs from '@/components/SectionTabs.vue'
import ModelTable from '@/components/ModelTable.vue'
import ModelDetailDialog from '@/components/ModelDetailDialog.vue'
import { modelsMessages } from '@/locales/models'
import { useModelsStore } from '@/stores/models'
import { useRuntimeStore } from '@/stores/runtime'
import type { AbilityGroup, ModelAbilityFilter, ModelViewItem } from '@/types/models'

const { locale } = useI18n()
const msg = computed(() => (locale.value === 'en' ? modelsMessages.en : modelsMessages['zh-CN']))

const modelsStore = useModelsStore()
const runtimeStore = useRuntimeStore()

const dirInput = ref('')
const residencyOpen = ref(false)
const directoryOpen = ref(false)
const importOpen = ref(false)
const importing = ref(false)

async function refreshAfterImport() {
  await Promise.all([modelsStore.refreshAll(), runtimeStore.refreshSnapshot()])
}

watch(
  () => modelsStore.directoryInfo,
  (info) => {
    if (!info) return
    dirInput.value = info.configuredDir || info.currentDir || ''
  },
  { immediate: true }
)

const abilityTabs: ModelAbilityFilter[] = ['all', 'asr_vad', 'tts', 'text', 'embedding']

const categories = computed(() => abilityTabs.map(id => ({ id, label: msg.value.tabs[id] })))

async function handleApplyDir() {
  await modelsStore.setModelDirectory(dirInput.value.trim())
}

async function handleResetDir() {
  dirInput.value = ''
  await modelsStore.setModelDirectory('')
}

onMounted(() => {
  modelsStore.initEvents()
  void modelsStore.refreshAll()
})

onUnmounted(() => {
  modelsStore.disposeEvents()
})

function formatMemory(bytes: number | null | undefined): string {
  if (bytes == null || bytes < 0) return msg.value.overview.unknown
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}

function formatBudget(used: number | undefined, total: number | undefined): string {
  if (!total || total <= 0) return msg.value.overview.unknown
  const usedMB = ((used ?? 0) / (1024 * 1024)).toFixed(1)
  const totalMB = (total / (1024 * 1024)).toFixed(1)
  return `${usedMB} / ${totalMB} MB`
}

const releaseNotice = computed(() => {
  const res = modelsStore.lastReleaseResult
  if (!res) return ''
  if (res.released.length === 0) {
    return msg.value.overview.releaseNone
  }
  const base = msg.value.overview.releaseSuccess.replace('{count}', String(res.released.length))
  const skippedKeys = res.skipped ? Object.keys(res.skipped) : []
  if (skippedKeys.length > 0) {
    return `${base} · ${msg.value.overview.releaseSkipped.replace('{models}', skippedKeys.join(', '))}`
  }
  return base
})

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return msg.value.overview.unknown
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(0)} KB`
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`
}

interface CapabilityCard {
  group: AbilityGroup
  label: string
  icon: Component
  statusText: string
  statusTone: string
  modelsText: string
  spaceText: string
  nextText: string
  actionLabel: string
  actionDisabled: boolean
  run: () => void
}

// 首屏能力引导：仅由目录条目真实字段（state/进度/磁盘与档案字节）推导，不伪造可用性或空间
const capabilityCards = computed<CapabilityCard[]>(() => {
  const guide = msg.value.capabilityGuide
  const defs: Array<{ group: AbilityGroup; label: string; icon: Component }> = [
    { group: 'asr_vad', label: guide.transcribe, icon: Mic },
    { group: 'tts', label: guide.speak, icon: Volume2 },
    { group: 'text', label: guide.polish, icon: Sparkles },
    { group: 'embedding', label: guide.embedding, icon: Network }
  ]

  const pick = (list: ModelViewItem[]): ModelViewItem =>
    list.find((m) => m.defaultForAbility || m.recommended) ?? list[0]

  return defs.map((def) => {
    const group = modelsStore.groupedModels[def.group] ?? []
    const items = def.group === 'asr_vad' ? group.filter(m => m.task === 'asr') : group
    const stateOf = (m: ModelViewItem) => (m.state || '').toUpperCase()
    const progressOf = (m: ModelViewItem) =>
      modelsStore.progressByModel[m.id] ?? m.activeOperation
    const loaded = items.filter((m) => ['READY', 'LOADED'].includes(stateOf(m)))
    const failed = items.filter(
      (m) => progressOf(m)?.stage === 'failed' || stateOf(m) === 'FAILED'
    )
    const loading = items.filter((m) => {
      const stage = progressOf(m)?.stage
      return (
        ['LOADING', 'UNLOADING'].includes(stateOf(m)) ||
        stage === 'queued' ||
        stage === 'downloading' ||
        stage === 'verifying' ||
        stage === 'loading' ||
        Boolean(modelsStore.actionBusy[m.id])
      )
    })
    const installed = items.filter(m => !loading.includes(m) && !failed.includes(m)).filter(
      (m) => m.installedOnDisk || ['INSTALLED', 'VERIFIED', 'READY', 'LOADED'].includes(stateOf(m))
    )
    const unknown = items.filter((m) => !m.state || stateOf(m) === 'UNKNOWN')
    const installedIds = new Set(installed.map((m) => m.id))
    const unknownIds = new Set(unknown.map((m) => m.id))
    const missing = items.filter((m) => !installedIds.has(m.id) && !unknownIds.has(m.id))

    const diskSum = installed.reduce((sum, m) => sum + (m.diskSizeBytes > 0 ? m.diskSizeBytes : 0), 0)
    const diskText =
      installed.length > 0 && diskSum > 0
        ? guide.spaceOnDisk.replace('{size}', formatBytes(diskSum))
        : guide.spaceUnknown
    const neededText = (list: ModelViewItem[]): string => {
      if (list.length === 0 || list.some((m) => !m.archiveSizeBytes || m.archiveSizeBytes <= 0)) {
        return guide.spaceUnknown
      }
      const sum = list.reduce((total, m) => total + m.archiveSizeBytes, 0)
      return guide.spaceNeeded.replace('{size}', formatBytes(sum))
    }
    const idsOf = (list: ModelViewItem[]) => list.map((m) => m.id).join(', ')

    let statusText = guide.statusEmpty
    let statusTone = 'bg-[var(--bg)] text-[var(--muted)]'
    let modelsText = ''
    let spaceText = ''
    let nextText = guide.emptyNext
    let actionLabel = guide.actionViewAll
    let actionDisabled = false
    let run = () => modelsStore.setAbilityFilter('all')

    if (loaded.length > 0) {
      const rep = pick(loaded)
      statusText = guide.statusAvailable
      statusTone = 'bg-[var(--green-light)] text-[var(--green)]'
      modelsText = idsOf([...loaded, ...group.filter(m => m.task === 'vad' && ['READY', 'LOADED'].includes(stateOf(m)))])
      spaceText = diskText
      nextText = guide.actionUse.replace('{id}', rep.id)
      actionLabel = guide.actionView.replace('{id}', rep.id)
      run = () => void modelsStore.openDetail(rep.id)
    } else if (installed.length > 0) {
      const rep = pick(installed)
      statusText = guide.statusInstalled
      statusTone = 'bg-[var(--accent-light)] text-[var(--accent)]'
      modelsText = idsOf(installed)
      spaceText = diskText
      if (rep.canLoad && (rep.id !== LOCAL_PARAKEET_ID || rep.localStartupAllowed || rep.localParakeetEnabled || modelsStore.overview?.ownership === 'external')) {
        nextText = guide.actionLoad.replace('{id}', rep.id)
        actionLabel = guide.actionLoad.replace('{id}', rep.id)
        actionDisabled = Boolean(modelsStore.actionBusy[rep.id])
        run = () => void modelsStore.loadModel(rep.id)
      } else {
        nextText = guide.actionView.replace('{id}', rep.id)
        actionLabel = guide.actionView.replace('{id}', rep.id)
        run = () => void modelsStore.openDetail(rep.id)
      }
    } else if (failed.length > 0) {
      const rep = pick(failed)
      statusText = guide.statusFailed
      statusTone = 'bg-[var(--danger-light)] text-[var(--danger)]'
      modelsText = idsOf(failed)
      spaceText = neededText([rep])
      nextText = guide.actionRetry.replace('{id}', rep.id)
      actionLabel = guide.actionRetry.replace('{id}', rep.id)
      run = () => void modelsStore.openDetail(rep.id)
    } else if (loading.length > 0) {
      const rep = pick(loading)
      statusText = guide.statusLoading
      statusTone = 'bg-[var(--accent-light)] text-[var(--accent)]'
      modelsText = idsOf(loading)
      spaceText = neededText([rep])
      nextText = guide.actionView.replace('{id}', rep.id)
      actionLabel = guide.actionView.replace('{id}', rep.id)
      run = () => void modelsStore.openDetail(rep.id)
    } else if (missing.length > 0) {
      const rep =
        missing.find((m) => m.downloadable && (m.defaultForAbility || m.recommended)) ??
        missing.find((m) => m.downloadable) ??
        pick(missing)
      statusText = guide.statusMissing
      modelsText = rep.id
      spaceText = neededText([rep])
      nextText = rep.downloadable
        ? guide.actionDownload.replace('{id}', rep.id)
        : guide.actionView.replace('{id}', rep.id)
      actionLabel = nextText
      run = () => void modelsStore.openDetail(rep.id)
    } else if (unknown.length > 0) {
      const rep = pick(unknown)
      statusText = guide.statusUnknown
      modelsText = idsOf(unknown)
      spaceText = guide.spaceUnknown
      nextText = guide.actionRefreshUnknown.replace('{id}', rep.id)
      actionLabel = guide.actionRefreshUnknown.replace('{id}', rep.id)
      actionDisabled = modelsStore.loadingCatalog
      run = () => void modelsStore.refreshAll()
    }

    return {
      group: def.group,
      label: def.label,
      icon: def.icon,
      statusText,
      statusTone,
      modelsText,
      spaceText,
      nextText,
      actionLabel,
      actionDisabled,
      run
    }
  })
})
const missingLabels = computed(() => capabilityCards.value
  .filter(card => card.statusText === msg.value.capabilityGuide.statusMissing)
  .map(card => msg.value.tabs[card.group]).join(' · '))
</script>

<template>
  <div class="space-y-3">
    <PageHeader :title="msg.title" :subtitle="msg.subtitle">
      <template #actions>
        <StatusIndicator v-if="runtimeStore.snapshot.connState !== 'connected'" :status="runtimeStore.snapshot.connState" />
      </template>
    </PageHeader>

    <ModelCatalog :runtime-epoch="runtimeStore.snapshot.epoch">
      <button type="button" class="v-btn v-btn-secondary px-3 py-1.5 text-xs"
        data-testid="import-toggle" aria-controls="local-import" :aria-expanded="importOpen"
        :disabled="importing" @click="importOpen = !importOpen">
        <FolderOpen class="h-3.5 w-3.5" aria-hidden="true" />
        {{ importOpen ? (locale === 'en' ? 'Close import' : '收起导入') : (locale === 'en' ? 'Import local model' : '导入本地模型') }}
      </button>
    </ModelCatalog>
    <ModelImport v-if="importOpen" id="local-import" @installing="importing = $event" @installed="refreshAfterImport" />
    <SpeechKit
      v-if="['all','asr_vad'].includes(modelsStore.abilityFilter)"
      :items="modelsStore.models"
      :busy="modelsStore.isModelBusy('dictation-basic')"
      :progress="modelsStore.progressByModel['dictation-basic']"
      @install="modelsStore.setLicenseAccepted('dictation-basic', true); modelsStore.installModel('dictation-basic')"
      @cancel="modelsStore.cancelInstall('dictation-basic')"
    />
    <div class="filters">
      <SectionTabs prefix="ability-tab" :label="msg.title" :active="modelsStore.abilityFilter"
        :items="categories" @choose="modelsStore.setAbilityFilter"/>
      <label class="flex items-center gap-2 text-xs text-[var(--muted)]" :title="msg.advancedHint">
        <span>{{ msg.advancedMode }}</span>
          <input
            type="checkbox"
            class="v-switch"
            :checked="modelsStore.advancedMode"
            data-testid="advanced-mode-toggle"
            @change="modelsStore.toggleAdvanced(($event.target as HTMLInputElement).checked)"
          />
      </label>
    </div>
    <div role="tabpanel" id="ability-tab-panel" :aria-labelledby="'ability-tab-' + modelsStore.abilityFilter">
      <div class="catalog-top">
        <h2 class="font-semibold text-sm">{{ locale === 'en' ? 'Local models' : '本机模型' }}</h2>
    <details class="catalog-guide" data-testid="capability-guide">
      <summary class="cursor-pointer text-xs text-[var(--muted)]">
        {{ msg.capabilityGuide.title }}
        <span v-if="!modelsStore.loadingCatalog && missingLabels" class="ml-2 text-xs font-normal text-[var(--muted)]">
          {{ msg.capabilityGuide.statusMissing }} · {{ missingLabels }}
        </span>
      </summary>
      <div class="mt-3 grid grid-cols-1 gap-3 md:grid-cols-2">
        <article
          v-for="card in capabilityCards"
          :key="card.group"
          :data-testid="`capability-${card.group}`"
          class="flex min-w-0 flex-col rounded-lg border border-[var(--line)] bg-[var(--bg)]/60 p-4"
        >
          <div class="flex flex-wrap items-center gap-2">
            <component :is="card.icon" class="h-4 w-4 shrink-0 text-[var(--accent)]" />
            <h3 class="text-sm font-semibold text-[var(--ink)]">{{ card.label }}</h3>
            <span
              class="inline-flex rounded-full px-2 py-0.5 text-xs font-medium"
              :class="card.statusTone"
            >
              {{ card.statusText }}
            </span>
          </div>
          <p v-if="card.modelsText" class="mt-2 break-all text-xs text-[var(--ink)]">
            {{ msg.capabilityGuide.modelsPrefix }}{{ card.modelsText }}
          </p>
          <p v-if="card.spaceText" class="mt-1 text-xs text-[var(--muted)]">{{ card.spaceText }}</p>
          <p class="mt-1 text-xs text-[var(--ink)]">
            {{ msg.capabilityGuide.nextStepPrefix }}{{ card.nextText }}
          </p>
          <button
            type="button"
            class="v-btn v-btn-secondary mt-3 self-start px-3 py-1.5 text-xs"
            :data-testid="`capability-action-${card.group}`"
            :disabled="card.actionDisabled"
            :aria-label="card.actionLabel"
            @click="card.run()"
          >
            {{ card.actionLabel }}
          </button>
        </article>
      </div>
    </details>
          <button
            type="button"
            class="inline-flex items-center gap-1 text-xs text-[var(--muted)]"
            data-testid="directory-toggle"
            aria-controls="directory-content"
            :aria-expanded="directoryOpen"
            @click="directoryOpen = !directoryOpen"
          >
            <FolderOpen :size="15" aria-hidden="true" /> {{ msg.directory.title }}
            <ChevronDown class="h-4 w-4 shrink-0 transition-transform" :class="{ 'rotate-180': directoryOpen }" />
          </button>
        <button
          type="button"
          class="inline-flex items-center gap-1 text-xs text-[var(--muted)]"
          :disabled="modelsStore.loadingCatalog"
          data-testid="refresh-models-btn"
          @click="modelsStore.refreshAll()"
        >
          <RefreshCw class="h-3.5 w-3.5" :class="{ 'animate-spin': modelsStore.loadingCatalog }" />
          {{ msg.refreshBtn }}
        </button>
      </div>
      <section v-show="directoryOpen" class="v-card mb-4 px-4 py-3" data-testid="model-directory-card">
      <div v-if="directoryOpen" id="directory-content">
      <p class="mt-2 text-xs break-all text-[var(--muted)]" data-testid="current-model-dir">
        {{ msg.directory.currentLabel }}：
        <span class="font-mono text-[var(--ink)]">
          {{ modelsStore.directoryInfo?.currentDir || msg.directory.defaultEmpty }}
        </span>
      </p>
      <div class="mt-3 flex flex-wrap items-center gap-2">
        <input
          v-model="dirInput"
          type="text"
          class="min-w-0 flex-1 basis-56 rounded-lg border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 font-mono text-xs text-[var(--ink)] focus:border-[var(--accent)] focus:outline-none"
          :placeholder="msg.directory.placeholder"
          :disabled="modelsStore.directoryBusy"
          data-testid="model-dir-input"
        />
        <button
          type="button"
          class="v-btn v-btn-secondary px-3 py-1.5 text-xs"
          :disabled="modelsStore.directoryBusy"
          data-testid="pick-model-dir-btn"
          @click="modelsStore.pickAndSetModelDirectory()"
        >
          <FolderOpen class="h-3.5 w-3.5" />
          {{ msg.directory.chooseBtn }}
        </button>
        <button
          type="button"
          class="v-btn v-btn-primary px-3 py-1.5 text-xs"
          :disabled="modelsStore.directoryBusy"
          data-testid="apply-model-dir-btn"
          @click="handleApplyDir"
        >
          {{ modelsStore.directoryBusy ? msg.directory.saving : msg.directory.applyBtn }}
        </button>
        <button
          type="button"
          class="v-btn v-btn-secondary px-3 py-1.5 text-xs"
          :disabled="modelsStore.directoryBusy || !modelsStore.directoryInfo?.configuredDir"
          data-testid="reset-model-dir-btn"
          @click="handleResetDir"
        >
          <RotateCcw class="h-3.5 w-3.5" />
          {{ msg.directory.resetBtn }}
        </button>
      </div>

      <p
        v-if="modelsStore.directoryInfo?.notice"
        data-testid="model-dir-external-notice"
        class="mt-2 flex items-center gap-1.5 text-xs text-[var(--warn)]"
      >
        <Info class="h-3.5 w-3.5 shrink-0" />
        {{ modelsStore.directoryInfo.notice }}
      </p>
      <p
        v-else-if="modelsStore.directoryInfo && !modelsStore.directoryInfo.exists && modelsStore.directoryInfo.currentDir"
        class="mt-2 text-xs text-[var(--muted)]"
      >
        {{ msg.directory.notExistsHint }}
      </p>
      <p
        v-if="modelsStore.directoryError"
        data-testid="model-dir-error"
        class="mt-2 text-xs text-[var(--danger)]"
      >
        {{ modelsStore.directoryError.code }}: {{ modelsStore.directoryError.message }}
      </p>
      </div>
    </section>
    <!-- 空状态 -->
    <div
      v-if="!modelsStore.loadingCatalog && modelsStore.models.length === 0"
      class="v-card p-8 text-center"
      data-testid="models-empty-state"
    >
      <div class="text-sm font-medium text-[var(--ink)]">{{ msg.empty.title }}</div>
      <p class="mt-1 text-xs text-[var(--muted)]">{{ msg.empty.desc }}</p>
    </div>

    <!-- 模型目录（默认展示全部支持模型，高级模式显示技术字段） -->
    <ModelTable
      v-else
      :external="modelsStore.overview?.ownership === 'external'"
      :models="modelsStore.filteredModels"
      :grouped-models="modelsStore.groupedModels"
      :advanced="modelsStore.advancedMode"
      :busy-map="modelsStore.actionBusy"
      :progress-map="modelsStore.progressByModel"
      @open-detail="modelsStore.openDetail"
      @cancel-install="modelsStore.cancelInstall"
      @load="modelsStore.loadModel"
      @unload="modelsStore.unloadModel"
      @toggle-autoload="modelsStore.toggleAutoLoad"
    />
    </div>
    <!-- 资源与驻留概览（默认折叠） + 释放空闲内存 -->
    <div class="flex flex-wrap items-start gap-3">
    <section class="v-card min-w-0 grow px-4 py-2" :class="residencyOpen ? 'basis-full' : 'basis-[29rem]'" data-testid="resource-overview-card">
      <div class="flex flex-wrap items-center justify-between gap-4">
        <div class="flex items-center gap-3">
          <div class="flex h-9 w-9 items-center justify-center rounded-lg bg-[var(--accent-light)] text-[var(--accent)]">
            <Cpu class="h-4 w-4" />
          </div>
          <div>
            <div class="flex flex-wrap items-center gap-2">
              <button
                type="button"
                class="inline-flex items-center gap-1 text-sm font-semibold text-[var(--ink)]"
                data-testid="residency-toggle"
                aria-controls="residency-content"
                :aria-expanded="residencyOpen"
                @click="residencyOpen = !residencyOpen"
              >
                {{ msg.overview.title }}
                <ChevronDown class="h-4 w-4 shrink-0 transition-transform" :class="{ 'rotate-180': residencyOpen }" />
              </button>
              <span class="inline-flex rounded-full bg-[var(--green-light)] px-2 py-0.5 text-xs font-medium text-[var(--green)]">
                {{ msg.localFirstBadge }}
              </span>
              <span
                data-testid="autoload-summary"
                class="inline-flex rounded-full bg-[var(--accent-light)] px-2 py-0.5 text-xs font-medium text-[var(--accent)]"
              >
                {{ msg.overview.autoLoadSummary.replace('{count}', String(modelsStore.autoLoadModels.length)) }}
              </span>
            </div>
          </div>
        </div>

        <button
          type="button"
          class="v-btn v-btn-secondary px-3.5 py-1.5 text-xs"
          :disabled="modelsStore.releasingIdle || (modelsStore.overview?.idleLoadedModels ?? 0) === 0"
          data-testid="release-idle-btn"
          @click="modelsStore.releaseIdleModels()"
        >
          <Trash2 class="h-3.5 w-3.5" />
          {{ modelsStore.releasingIdle ? msg.releasingBtn : msg.releaseIdleBtn }}
        </button>
      </div>

      <div v-if="residencyOpen" id="residency-content">
      <p class="mt-2 text-xs text-[var(--muted)]">{{ msg.overview.subtitle }}</p>
      <div class="mt-3 grid grid-cols-2 gap-3 sm:grid-cols-3">
        <div class="rounded-lg border border-[var(--line)] bg-[var(--bg)]/60 px-3 py-2.5">
          <div class="text-xs text-[var(--muted)]">{{ msg.overview.loadedModels }}</div>
          <div class="mt-0.5 text-base font-semibold tabular-nums text-[var(--ink)]" data-testid="overview-loaded">
            {{ modelsStore.overview?.loadedModels ?? 0 }}
          </div>
        </div>
        <div class="rounded-lg border border-[var(--line)] bg-[var(--bg)]/60 px-3 py-2.5">
          <div class="text-xs text-[var(--muted)]">{{ msg.overview.idleModels }}</div>
          <div class="mt-0.5 text-base font-semibold tabular-nums text-[var(--ink)]" data-testid="overview-idle">
            {{ modelsStore.overview?.idleLoadedModels ?? 0 }}
          </div>
        </div>
        <div class="rounded-lg border border-[var(--line)] bg-[var(--bg)]/60 px-3 py-2.5">
          <div class="text-xs text-[var(--muted)]">{{ msg.overview.inUseModels }}</div>
          <div class="mt-0.5 text-base font-semibold tabular-nums text-[var(--ink)]" data-testid="overview-in-use">
            {{ modelsStore.overview?.inUseModels ?? 0 }}
          </div>
        </div>
        <div class="rounded-lg border border-[var(--line)] bg-[var(--bg)]/60 px-3 py-2.5">
          <div class="text-xs text-[var(--muted)]">{{ msg.overview.activeTasks }}</div>
          <div class="mt-0.5 text-base font-semibold tabular-nums text-[var(--ink)]">
            {{ modelsStore.overview?.activeTasks ?? 0 }}
          </div>
        </div>
        <div class="rounded-lg border border-[var(--line)] bg-[var(--bg)]/60 px-3 py-2.5">
          <div class="flex items-center gap-1 text-xs text-[var(--muted)]">
            <HardDrive class="h-3 w-3" />
            {{ msg.overview.memoryUsage }}
          </div>
          <div class="mt-0.5 text-sm font-semibold tabular-nums text-[var(--ink)]">
            {{ formatMemory(modelsStore.overview?.memoryBytes) }}
          </div>
        </div>
        <div class="rounded-lg border border-[var(--line)] bg-[var(--bg)]/60 px-3 py-2.5">
          <div class="flex items-center gap-1 text-xs text-[var(--muted)]">
            <Layers class="h-3 w-3" />
            {{ msg.overview.audioBudget }}
          </div>
          <div class="mt-0.5 text-sm font-semibold tabular-nums text-[var(--ink)]">
            {{
              formatBudget(
                modelsStore.overview?.audioBudget.usedBytes,
                modelsStore.overview?.audioBudget.totalBytes
              )
            }}
          </div>
        </div>
      </div>

      <p class="mt-3 text-xs text-[var(--muted)]">{{ msg.overview.releaseNote }}</p>

      <p
        v-if="releaseNotice"
        data-testid="release-idle-notice"
        class="mt-3 flex items-center gap-1.5 text-xs text-[var(--green)]"
      >
        <Sparkles class="h-3.5 w-3.5" />
        {{ releaseNotice }}
      </p>
      </div>
    </section>

    </div>

    <!-- 操作错误提示 -->
    <div
      v-if="modelsStore.actionError"
      data-testid="models-action-error"
      class="flex items-start gap-2 rounded-lg border border-[var(--danger-line)] bg-[var(--danger-light)] px-4 py-3 text-xs text-[var(--danger)]"
    >
      <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" />
      <span>{{ modelsStore.actionError.code }}: {{ modelsStore.actionError.message }}</span>
    </div>

    <!-- UI15 模型详情与操作弹窗 -->
    <ModelDetailDialog
      :open="modelsStore.detailOpen"
      :detail="modelsStore.selectedDetail"
      :loading="modelsStore.loadingDetail"
      :busy="modelsStore.selectedDetail ? modelsStore.isModelBusy(modelsStore.selectedDetail.id) : false"
      :accepted-license="
        modelsStore.selectedDetail ? Boolean(modelsStore.acceptedLicenses[modelsStore.selectedDetail.id]) : false
      "
      :progress="
        modelsStore.selectedDetail ? modelsStore.progressByModel[modelsStore.selectedDetail.id] : undefined
      "
      :managed="modelsStore.overview?.ownership === 'managed'"
      @local-parakeet="modelsStore.setLocalParakeetEnabled"
      :external-ownership="modelsStore.overview?.ownership === 'external'"
      :action-error="modelsStore.actionError"
      @close="modelsStore.closeDetail"
      @update:accepted-license="
        (val) => modelsStore.selectedDetail && modelsStore.setLicenseAccepted(modelsStore.selectedDetail.id, val)
      "
      @install="modelsStore.installModel"
      @cancel-install="modelsStore.cancelInstall"
      @load="modelsStore.loadModel"
      @unload="modelsStore.unloadModel"
      @delete="modelsStore.deleteModel"
    />
  </div>
</template>

<style scoped>
.filters, .catalog-top { display:flex; flex-wrap:wrap; align-items:center; justify-content:space-between; gap:14px 18px; }
.filters { border-bottom:1px solid var(--line); }
.filters :deep(.section-tabs) { margin:0!important; border:0!important; }
.filters label { padding-bottom:9px; }
.catalog-top { margin:21px 0 16px; }
.catalog-top h2 { margin-right:auto; }
.catalog-guide[open] { order:5; flex-basis:100%; }
.catalog-top button:hover, .catalog-top summary:hover { color:var(--accent); }
[data-testid=resource-overview-card] { background:var(--surface); border-color:transparent; }
</style>
