<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  Mic,
  Volume2,
  Sparkles,
  Share2,
  Keyboard,
  ChevronRight
} from 'lucide-vue-next'
import logoUrl from '@/assets/voxkite_logo.svg'
import { needsPermission, useDictationPermissions } from '@/composables/useDictationPermissions'
import CapabilityCard from '@/components/CapabilityCard.vue'
import StatusIndicator from '@/components/StatusIndicator.vue'
import { getModelsBridge } from '@/services/models'
import { useRewriteStore } from '@/stores/rewrite'
import { useRuntimeStore } from '@/stores/runtime'
import { useDictationStore, formatHotkeyLabel } from '@/stores/dictation'
import { usePreferenceStore } from '@/stores/preferences'
import { useProfileStore } from '@/stores/profiles'

const { t, locale } = useI18n()
const router = useRouter()
const store = useRuntimeStore()
const dictationStore = useDictationStore()
const profileStore = useProfileStore()
const preferences = usePreferenceStore()

const permissions = useDictationPermissions()
const configReady = ref(false)

onMounted(() => {
  void dictationStore.loadConfig().then(() => { configReady.value = !dictationStore.error })
  void profileStore.probeActiveTarget()
})

const enabledShortcutLines = computed(() => {
  const lines: string[] = []
  if (!configReady.value) return lines
  const hk = dictationStore.lastSavedHotkey
  if (hk.pttEnabled && hk.pttHotkey.trim()) {
    lines.push(t('home.heroShortcutPtt', { key: formatHotkeyLabel(hk.pttHotkey, locale.value) }))
  }
  if (hk.toggleEnabled && hk.toggleHotkey.trim()) {
    lines.push(t('home.heroShortcutToggle', { key: formatHotkeyLabel(hk.toggleHotkey, locale.value) }))
  }
  return lines
})

function modeLabel(mode: string): string {
  const key = `home.mode.${mode}`
  const label = t(key as never)
  return label === key ? mode : label
}

const currentModeText = computed(() => {
  const global = `${t('home.heroModeGlobal')} · ${modeLabel(dictationStore.textMode)}`
  const resolved = profileStore.activeResolved
  if (resolved?.matched) {
    const app = resolved.appName ? ` · ${resolved.appName}` : ''
    return `${global} · ${t('home.heroModeApp')}${app}: ${modeLabel(resolved.textMode)}`
  }
  return global
})

const micBlocked = computed(() => needsPermission(permissions.value?.microphone))
const globalBlocked = computed(() =>
  needsPermission(permissions.value?.accessibility) || needsPermission(permissions.value?.inputMonitoring)
)
const rewrite = useRewriteStore()
const smartMode = computed(() => {
  const resolved = profileStore.activeResolved
  const mode = resolved?.matched ? resolved.textMode : dictationStore.textMode
  return mode === 'smart' || mode === 'rewrite'
})
// Text capability includes deterministic correction, so it cannot tell us
// whether the optional local rewriting model is available.
watch([smartMode, () => store.isConnected, () => store.snapshot.epoch], ([smart, connected]) => {
  if (smart && connected) void rewrite.refreshCapabilities()
}, { immediate: true })
const modelStates = computed(() => {
  const asr = store.snapshot.capabilities.asr.status
  return smartMode.value ? [asr, rewrite.capabilities.llmStatus] : [asr]
})
// A working default ASR model does not imply the user's explicit override is
// installed. Never turn a failed catalogue request into a missing-model alert.
const overrideState = ref<'unknown' | 'missing' | 'available'>('unknown')
watch(
  [() => preferences.preferences.audio.dictationModel, () => store.isConnected, () => store.snapshot.epoch],
  async ([id, connected], _, onCleanup) => {
    overrideState.value = 'unknown'
    if (!id || !connected) return
    let stale = false
    onCleanup(() => { stale = true })
    try {
      const catalog = await getModelsBridge().listCatalog(true)
      if (stale) return
      const model = catalog.find(m => m.id === id && m.task === 'asr')
      if (!model) return
      if (model.verification === 'blocked' || /^(incompatible|error|failed)$/i.test(model.state)) {
        overrideState.value = 'missing'
      } else if (model.installedOnDisk || /^(ready|loaded|installed)$/i.test(model.state)) {
        overrideState.value = 'available'
      } else if (model.installedOnDisk === false && !model.activeOperation) {
        overrideState.value = 'missing'
      }
    } catch {
      if (!stale) overrideState.value = 'unknown'
    }
  },
  { immediate: true }
)
const modelIssue = computed(() => store.isConnected && (overrideState.value === 'missing' ||
  modelStates.value.some(state => ['missing', 'error', 'incompatible'].includes(state))))
const status = computed(() => {
  if (dictationStore.isActive && !dictationStore.previewVisible) {
    return dictationStore.snapshot.state === 'recording' ? 'recording' : 'busy'
  }
  if (!store.isConnected) return 'offline'
  if (modelIssue.value) return 'model'
  if (micBlocked.value || globalBlocked.value) return 'blocked'
  if (modelStates.value.some(state => ['loading', 'busy'].includes(state))) return 'busy'
  const p = permissions.value
  if (!store.snapshot.healthy || !store.snapshot.ready || !configReady.value || !p ||
      preferences.prefsLoading || preferences.prefsError || preferences.permissionsLoading || preferences.permissionsError ||
      (preferences.preferences.audio.dictationModel && overrideState.value === 'unknown') ||
      ![p.microphone, p.accessibility, p.inputMonitoring].every(item => item?.state === 'granted' && item.granted) ||
      (smartMode.value && !rewrite.capabilities.llmAvailable) ||
      modelStates.value.some(state => state !== 'available')) return 'check'
  if (!enabledShortcutLines.value.length || dictationStore.saveWarning ||
      dictationStore.conflicts.some(conflict => conflict.severity === 'error')) return 'disabled'
  return 'ready'
})

function openVoiceTrial() {
  if (micBlocked.value) void preferences.openPermissionSettings('microphone')
  else go('/dictation?tab=general&focus=try')
}

// A static motif, not a simulated audio level or live microphone indicator.
const wave = [5,9,15,8,12,21,17,30,20,10,16,26,38,53,34,24,11,19,10,8,13,26,43,32,18,35,49,61,39,26,17,24,13,8,17,27,36,25,18,12,7,13,8,5]

const cpuDisplay = computed(() => {
  const v = store.snapshot.resources.cpuPercent
  if (v === null || v === undefined) return t('home.metricUnknown')
  return `${Math.round(v)}%`
})

const memoryDisplay = computed(() => {
  const bytes = store.snapshot.resources.memoryBytes
  if (bytes === null || bytes === undefined) return t('home.metricUnknown')
  return `${Math.round(bytes / (1024 * 1024))} MB`
})

const collectedAtDisplay = computed(() => {
  const v = store.snapshot.resources.collectedAt
  if (!v) return ''
  const date = new Date(v)
  if (Number.isNaN(date.getTime())) return v
  try {
    return new Intl.DateTimeFormat(locale.value === 'en' ? 'en-US' : 'zh-CN', {
      dateStyle: 'medium',
      timeStyle: 'medium'
    }).format(date)
  } catch {
    return v
  }
})

const serviceSummaryText = computed(() => {
  if (!store.isConnected) return t('home.noInstance')
  return `${store.snapshot.resources.performanceMode} · ${t('ownership.' + store.snapshot.ownership)}`
})

function go(path: string) {
  void router.push(path)
}
</script>

<template>
  <div>
    <section class="home-hero" aria-labelledby="home-headline">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <div class="flex items-center gap-2 text-sm font-semibold">
          <img :src="logoUrl" alt="" class="h-6 w-6" />
          {{ t('home.heroBadge') }}
        </div>
        <span role="status" data-testid="home-dictation-status" :data-state="status" class="hero-status text-xs">
          {{ t('home.heroStatus.' + status) }}
        </span>
      </div>
      <h1 id="home-headline" class="window-drag mt-2 text-2xl font-semibold leading-tight tracking-tight">
        {{ t('home.heroTitle') }}
      </h1>
      <p class="hero-note mt-1 text-xs">{{ t('home.heroDesc') }}</p>
      <div class="home-meter" aria-hidden="true">
        <i v-for="(h, idx) in wave" :key="idx" :style="{ height: h + 'px' }" />
      </div>
      <div class="hero-tools">
        <button type="button" class="v-btn hero-primary" data-testid="home-primary-action" @click="openVoiceTrial">
          <Mic class="h-4 w-4" aria-hidden="true" />
          {{ t(micBlocked ? 'home.heroPermissionBtn' : 'home.heroStartBtn') }}
        </button>
        <div class="min-w-0 flex-1">
          <p class="flex flex-wrap gap-x-4 text-sm" data-testid="home-shortcut-summary">
            <span v-for="line in enabledShortcutLines" :key="line">{{ line }}</span>
            <span v-if="!enabledShortcutLines.length">{{ t(configReady ? 'home.heroNoShortcut' : 'home.heroSettingsUnknown') }}</span>
          </p>
          <p v-if="configReady" class="hero-note mt-1 text-xs" data-testid="home-current-mode">
            {{ currentModeText }}
          </p>
        </div>
        <button type="button" class="v-btn hero-secondary" data-testid="home-hotkey-action"
          @click="go('/dictation?tab=general&focus=shortcut')">
          <Keyboard class="h-4 w-4" aria-hidden="true" />
          {{ t('home.heroHotkeyBtn') }}
        </button>
      </div>
      <div v-if="globalBlocked || modelIssue" class="mt-3 flex flex-wrap gap-4 text-xs">
        <button v-if="globalBlocked" type="button" class="hero-link" data-testid="home-permission-action"
          @click="go('/dictation?tab=general&focus=permissions')">{{ t('home.heroPermissions') }}</button>
        <button v-if="modelIssue" type="button" class="hero-link" data-testid="home-model-action"
          @click="go('/models')">{{ t('home.heroModels') }}</button>
      </div>
    </section>

    <!-- AI 能力四卡 -->
    <section class="mt-4">
      <div class="mb-3 flex items-center justify-between">
        <h2 class="text-sm font-semibold text-[var(--ink)]">{{ t('home.capabilitiesTitle') }}</h2>
        <span class="text-xs text-[var(--muted)]">{{ t('home.capabilitiesHint') }}</span>
      </div>
      <div class="home-workspace grid gap-3">
        <CapabilityCard
          :title="t('home.capAsrTitle')"
          :description="t('home.capAsrDesc')"
          :status="store.snapshot.capabilities.asr.status"
          :action-label="t('home.actionUse')"
          :icon="Mic"
          @select="go('/asr')"
        />
        <CapabilityCard
          :title="t('home.capTtsTitle')"
          :description="t('home.capTtsDesc')"
          :status="store.snapshot.capabilities.tts.status"
          :action-label="t('home.actionUse')"
          :icon="Volume2"
          @select="go('/tts')"
        />
        <CapabilityCard
          :title="t('home.capTextTitle')"
          :description="t('home.capTextDesc')"
          :status="store.snapshot.capabilities.text.status"
          :action-label="t('home.actionUse')"
          :icon="Sparkles"
          @select="go('/text')"
        />
        <CapabilityCard
          :title="t('home.capEmbTitle')"
          :description="t('home.capEmbDesc')"
          :status="store.snapshot.capabilities.embedding.status"
          :action-label="t('home.actionView')"
          :icon="Share2"
          @select="go('/developer')"
        />
      </div>
    </section>

    <!-- 底部两栏：本地 AI 服务 + 快捷操作 -->
    <section class="mt-4 grid grid-cols-1 gap-3 md:grid-cols-2">
      <div class="v-card flex flex-col gap-4 p-5">
        <div class="flex flex-wrap items-center justify-between gap-2">
          <h2 class="text-sm font-semibold text-[var(--ink)]">{{ t('home.serviceCardTitle') }}</h2>
          <StatusIndicator :status="store.snapshot.connState" />
        </div>

        <button
          type="button"
          class="v-btn v-btn-secondary self-start"
          data-testid="home-manage-service"
          @click="store.openServiceDialog()"
        >
          <span>{{ t('home.serviceManageBtn') }}</span>
          <ChevronRight class="h-3.5 w-3.5" aria-hidden="true" />
        </button>

        <details class="mt-auto border-t border-[var(--line)] pt-3">
          <summary class="cursor-pointer rounded text-sm text-[var(--muted)] hover:text-[var(--ink)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--accent)]">
            {{ t('home.resourceUsage') }}
          </summary>
          <div class="mt-5 grid grid-cols-3 gap-4">
            <div>
              <div class="text-xs text-[var(--muted)]">{{ t('home.metricCpu') }}</div>
              <div class="mt-1 text-xl font-bold tabular-nums text-[var(--ink)]" data-testid="metric-cpu">
                {{ cpuDisplay }}
              </div>
              <div
                v-if="store.snapshot.resources.cpuPercent !== null && store.snapshot.resources.cpuPercent !== undefined"
                class="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-[var(--bg)]"
              >
                <div
                  class="h-full rounded-full bg-[var(--accent)] transition-all"
                  :style="{ width: `${Math.min(100, Math.max(0, store.snapshot.resources.cpuPercent))}%` }"
                />
              </div>
            </div>

            <div>
              <div class="text-xs text-[var(--muted)]">{{ t('home.metricMemory') }}</div>
              <div class="mt-1 text-xl font-bold tabular-nums text-[var(--ink)]" data-testid="metric-memory">
                {{ memoryDisplay }}
              </div>
            </div>

            <div>
              <div class="text-xs text-[var(--muted)]">{{ t('home.metricTasks') }}</div>
              <div class="mt-1 text-xl font-bold tabular-nums text-[var(--ink)]" data-testid="metric-tasks">
                {{ store.snapshot.resources.activeTasks }}
              </div>
              <div class="mt-1.5 text-xs text-[var(--muted)]">
                {{ store.isConnected ? t('home.sharedInstance') : t('home.noInstance') }}
              </div>
            </div>
          </div>

          <div class="mt-4 flex flex-wrap items-center justify-between gap-2 text-xs text-[var(--muted)]">
            <span>{{ serviceSummaryText }}</span>
            <time
              v-if="collectedAtDisplay"
              class="tabular-nums"
              data-testid="metric-collected-at"
              :datetime="store.snapshot.resources.collectedAt"
              :title="store.snapshot.resources.collectedAt"
            >
              {{ collectedAtDisplay }}
            </time>
          </div>
        </details>
      </div>

      <div class="v-card p-5">
        <h2 class="text-sm font-semibold text-[var(--ink)]">{{ t('home.quickActionsTitle') }}</h2>
        <div class="mt-3 divide-y divide-[var(--line)]">
          <div class="flex items-center justify-between gap-3 py-2.5">
            <div>
              <div class="text-sm font-medium text-[var(--ink)]">{{ t('home.quickTranscribeTitle') }}</div>
              <div class="text-xs text-[var(--muted)]">{{ t('home.quickTranscribeDesc') }}</div>
            </div>
            <button type="button" class="v-btn v-btn-secondary px-3 py-1 text-xs" data-testid="home-file-action" @click="go('/asr?tab=batch')">
              {{ t('home.btnOpen') }}
            </button>
          </div>
          <div class="flex items-center justify-between gap-3 py-2.5">
            <div>
              <div class="text-sm font-medium text-[var(--ink)]">{{ t('home.quickDictTitle') }}</div>
              <div class="text-xs text-[var(--muted)]">{{ t('home.quickDictDesc') }}</div>
            </div>
            <button
              type="button"
              class="v-btn v-btn-secondary px-3 py-1 text-xs"
              data-testid="home-open-dictionary"
              :aria-label="`${t('home.btnManage')} ${t('home.quickDictTitle')}`"
              @click="go('/dictation?tab=dictionary')"
            >
              {{ t('home.btnManage') }}
            </button>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.home-hero {
  --hero-title: #f5fbff;
  --hero-note: #c7daec;
  --hero-mint: #a1ead3;
  padding: 20px 24px;
  color: var(--hero-title);
  background: radial-gradient(ellipse at 80% 5%, #214763, transparent 70%), #112840;
  border: 1px solid #274561;
  border-radius: calc(var(--radius-card) + 5px);
}
:global(:root[data-theme="dark"] .home-hero) {
  background: radial-gradient(ellipse at 80% 5%, #1a384e, transparent 70%), #0d1e30;
  border-color: var(--line);
}
.hero-status {
  display: inline-flex;
  gap: .45rem;
  align-items: center;
  padding: .2rem .65rem;
  border-radius: 999px;
  background: #ffffff12;
  color: var(--hero-note);
}
.hero-status::before { content: ''; width: 6px; height: 6px; border-radius: 50%; background: currentColor; }
.hero-status[data-state=ready] { color: var(--hero-mint); }
.hero-status:is([data-state=recording], [data-state=model], [data-state=blocked]) { color: #ffdb9e; }
.hero-note { color: var(--hero-note); }
.home-meter {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: clamp(3px, .55cqw, 8px);
  height: 76px;
  color: var(--hero-mint);
}
.home-meter::before, .home-meter::after {
  content: '';
  flex: 1;
  height: 1px;
  background: linear-gradient(to right, transparent, #a1ead35e);
}
.home-meter::after { transform: scaleX(-1); }
.home-meter i { width: 3px; background: currentColor; border-radius: 4px; }
.home-meter i:nth-child(-n+9), .home-meter i:nth-last-child(-n+9) { opacity: .62; }
.hero-tools { display: flex; flex-wrap: wrap; gap: 1rem; align-items: center; }
.hero-primary { color: #112840; background: var(--hero-mint); border: 1px solid transparent; }
.hero-primary:hover { background: #c4f5e7; }
.hero-secondary { color: var(--hero-title); border: 1px solid #8da9be; }
.hero-secondary:hover { background: #ffffff1c; }
.hero-link { text-decoration: underline; text-underline-offset: .2rem; cursor: pointer; color: #ffdb9e; }
.home-hero button:focus-visible { outline-color: var(--hero-title); }
.home-workspace { grid-template-columns: repeat(2, minmax(0, 1fr)); }
@container (max-width: 42rem) {
  .home-hero { padding: 16px; }
  .hero-tools { gap: .7rem; }
  .hero-tools > div { order: 3; flex-basis: 100%; }
  .home-workspace { grid-template-columns: 1fr; }
}
</style>
