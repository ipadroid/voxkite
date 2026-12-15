<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { Mic, MicOff, Keyboard, ChevronRight, ArrowRight, BookOpen, History, SlidersHorizontal, Download, Server } from 'lucide-vue-next'
import PageHeader from '@/components/PageHeader.vue'
import liveIcon from '@/assets/captions.svg'
import fileIcon from '@/assets/transcribe.svg'
import readIcon from '@/assets/read-aloud.svg'
import textIcon from '@/assets/polish.svg'
import { needsPermission, useDictationPermissions } from '@/composables/useDictationPermissions'
import { getModelsBridge } from '@/services/models'
import { useRewriteStore } from '@/stores/rewrite'
import { useRuntimeStore } from '@/stores/runtime'
import { useDictationStore, formatHotkeyCaps } from '@/stores/dictation'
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

const shortcuts = computed(() => {
  const hk = dictationStore.lastSavedHotkey
  if (!configReady.value) return []
  return [
    { key: 'heroShortcutPtt', enabled: hk.pttEnabled, value: hk.pttHotkey },
    { key: 'heroShortcutToggle', enabled: hk.toggleEnabled, value: hk.toggleHotkey }
  ].filter(entry => entry.enabled && entry.value.trim())
    .map(entry => ({ key: entry.key, caps: formatHotkeyCaps(entry.value, locale.value) }))
})

const actions = [
  { id: 'live', icon: liveIcon, path: '/asr' },
  { id: 'file', icon: fileIcon, path: '/asr?tab=batch' },
  { id: 'tts', icon: readIcon, path: '/tts' },
  { id: 'text', icon: textIcon, path: '/text' }
] as const

function modeLabel(mode: string): string {
  const key = `home.mode.${mode}`
  const label = t(key as never)
  return label === key ? mode : label
}

const matchedApp = computed(() => {
  const resolved = profileStore.activeResolved
  return resolved?.matched && resolved.appName ? resolved : null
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
const overrideState = ref<'unknown' | 'missing' | 'available' | 'unavailable'>('unknown')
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
        overrideState.value = 'unavailable'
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
const modelIssue = computed(() => {
  if (!store.isConnected) return null
  const asr = store.snapshot.capabilities.asr.status
  if (overrideState.value === 'unavailable' || asr === 'error' || asr === 'incompatible') return 'unavailable'
  if (overrideState.value === 'missing' || asr === 'missing') return 'missing'
  return smartMode.value && ['missing', 'error', 'incompatible'].includes(rewrite.capabilities.llmStatus)
    ? 'text' : null
})
const missingNames = computed(() => [
  needsPermission(permissions.value?.accessibility) && t('home.accessibility'),
  needsPermission(permissions.value?.inputMonitoring) && t('home.inputMonitoring')
].filter(Boolean).join(locale.value.startsWith('en') ? ' and ' : '、'))

const status = computed(() => {
  if (dictationStore.isActive && !dictationStore.previewVisible) {
    return dictationStore.snapshot.state === 'recording' ? 'recording' : 'busy'
  }
  if (!store.isConnected) return ['connecting', 'reconnecting'].includes(store.snapshot.connState) ? 'check' : 'offline'
  if (micBlocked.value) return 'mic'
  if (modelIssue.value) return 'model'
  if (globalBlocked.value) return 'blocked'
  if (modelStates.value.some(state => ['loading', 'busy'].includes(state))) return 'busy'
  const p = permissions.value
  if (!store.snapshot.healthy || !store.snapshot.ready || !configReady.value || !p ||
      preferences.prefsLoading || preferences.prefsError || preferences.permissionsLoading || preferences.permissionsError ||
      (preferences.preferences.audio.dictationModel && overrideState.value === 'unknown') ||
      ![p.microphone, p.accessibility, p.inputMonitoring].every(item => item?.state === 'granted' && item.granted) ||
      (smartMode.value && !rewrite.capabilities.llmAvailable) ||
      modelStates.value.some(state => state !== 'available')) return 'check'
  if (!shortcuts.value.length || dictationStore.saveWarning ||
      dictationStore.conflicts.some(conflict => conflict.severity === 'error')) return 'disabled'
  return 'ready'
})

const headlineStatus = computed(() => {
  if (status.value === 'model' && modelIssue.value) {
    return t('home.fault.' + modelIssue.value, { mode: modeLabel(matchedApp.value?.textMode || dictationStore.textMode) })
  }
  return t('home.heroStatus.' + status.value, { permissions: missingNames.value })
})

function openVoiceTrial() {
  if (status.value === 'mic') void preferences.openPermissionSettings('microphone')
  else go('/dictation?tab=general&focus=try')
}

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
    <PageHeader :title="t('nav.home')" />
    <section class="hero" aria-labelledby="home-headline">
      <div class="hero-body">
        <div role="status" data-testid="home-dictation-status" :data-state="status"
          :aria-label="status === 'offline' ? t('status.' + store.snapshot.connState) : undefined"
          class="hero-status">{{ headlineStatus }}</div>
        <h2 id="home-headline">{{ t('home.heroTitle') }}</h2>
        <p class="hero-note">{{ t('home.heroDesc') }}</p>
        <div class="hero-actions">
          <button v-if="status === 'offline'" type="button" data-testid="home-manage-service"
            class="cta" @click="store.openServiceDialog()">
            <Server :size="18"/>{{ t('home.serviceManageBtn') }}
          </button>
          <button v-else-if="status === 'model'" type="button" data-testid="home-model-action"
            class="cta" @click="go('/models')">
            <Download v-if="modelIssue === 'missing'" :size="18"/>
            {{ t('home.modelAction.' + modelIssue) }}
          </button>
          <template v-else>
            <button type="button" data-testid="home-primary-action" class="cta"
              :disabled="status === 'busy' || status === 'recording'" @click="openVoiceTrial">
              <MicOff v-if="status === 'mic'" :size="18"/><Mic v-else :size="18"/>
              {{ t(status === 'mic' ? permissions?.microphone.state === 'denied' ? 'home.openSystem' : 'home.heroPermissionBtn' : 'home.heroStartBtn') }}
            </button>
            <button v-if="status === 'blocked'" type="button" data-testid="home-permission-action"
              class="underline" @click="go('/dictation?tab=general&focus=permissions')">{{ t('home.heroPermissions') }}</button>
            <button v-else-if="status === 'disabled'" type="button" class="underline"
              @click="go('/dictation?tab=general&focus=shortcut')">{{ t('home.heroHotkeyBtn') }}</button>
            <span v-else-if="status === 'ready' || status === 'check'">{{ t('home.trialHint') }}</span>
          </template>
        </div>
      </div>
      <div class="hero-footer">
        <div class="shortcuts" data-testid="home-shortcut-summary">
          <i18n-t v-for="line in shortcuts" :key="line.key" tag="span" :keypath="'home.' + line.key" scope="global">
            <template #key>
              <span class="keys">
                <template v-for="(cap, i) in line.caps" :key="i"><span v-if="i">+</span><kbd>{{ cap }}</kbd></template>
              </span>
            </template>
          </i18n-t>
          <span v-if="!shortcuts.length">{{ t(configReady ? 'home.heroNoShortcut' : 'home.heroSettingsUnknown') }}</span>
        </div>
        <button v-if="configReady" type="button" data-testid="home-current-mode" class="mode"
          @click="go('/dictation?tab=general&focus=mode')">
          <SlidersHorizontal :size="16"/>
          <span><span class="sr-only">{{ t('home.heroModeGlobal') }}: </span>{{ modeLabel(dictationStore.textMode) }}
            <span v-if="matchedApp"> · {{ matchedApp.appName }}: {{ modeLabel(matchedApp.textMode) }}</span>
          </span>
          <ChevronRight :size="15"/>
        </button>
      </div>
    </section>

    <h2 class="section-title">{{ t('home.capabilitiesTitle') }}</h2>
    <div class="home-actions">
      <button v-for="item in actions" :key="item.id" type="button"
        :data-testid="'home-' + item.id + '-action'"
        :aria-label="(item.id === 'live' || item.id === 'file' ? t('nav.asr') + ' · ' : '') + t('home.actions.' + item.id)"
        @click="go(item.path)">
        <ArrowRight class="arrow" :size="17" aria-hidden="true"/>
        <img :src="item.icon" width="50" height="50" alt="" />
        <h3>{{ t('home.actions.' + item.id) }}</h3>
        <p>{{ t('home.hints.' + item.id) }}</p>
      </button>
    </div>
    <div class="personal">
      <h2 class="section-title">{{ t('home.quickActionsTitle') }}</h2>
      <button type="button" data-testid="home-hotkey-action" @click="go('/dictation?tab=general&focus=shortcut')">
        <Keyboard :size="16"/>{{ t('home.heroHotkeyBtn') }}<ChevronRight :size="14"/>
      </button>
    </div>
    <div class="personal-links">
      <button type="button" data-testid="home-open-dictionary" @click="go('/dictation?tab=dictionary')">
        <BookOpen :size="21"/><span><strong>{{ t('home.quickDictTitle') }}</strong>{{ t('home.quickDictDesc') }}</span><ChevronRight :size="17"/>
      </button>
      <button type="button" data-testid="home-open-history" @click="go('/dictation?tab=history')">
        <History :size="21"/><span><strong>{{ t('home.history') }}</strong>{{ t('home.historyDesc') }}</span><ChevronRight :size="17"/>
      </button>
    </div>
    <details class="resources">
          <summary class="cursor-pointer rounded text-sm text-[var(--muted)] hover:text-[var(--ink)] focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-[var(--accent)]">
            {{ t('home.resourceUsage') }}
          </summary>
          <div class="grid grid-cols-3 gap-4">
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
                {{ store.snapshot.resources.activeTasks ?? '—' }}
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
</template>

<style scoped>
.hero {
  position:relative; overflow:hidden; isolation:isolate; border-radius:22px; color:white;
  background:radial-gradient(ellipse at 76% 57%,#15265155,transparent 65%),linear-gradient(105deg,#10192F,#090E1C);
  box-shadow:inset 0 0 0 1px #ffffff17;
}
.hero-body { position:relative; padding:29px 34px; isolation:isolate; }
.hero-body::before {
  content:""; position:absolute; inset:0 0 0 auto; width:66%; z-index:-1;
  background:url('@/assets/silk-hero.webp') center / 100% 100% no-repeat; pointer-events:none;
}
.hero-status, .hero-actions { display:flex; align-items:center; gap:9px; color:#D4DDED; font-size:var(--text-aux); }
.hero-status { max-width:46%; }
.hero-status::before { content:""; flex:none; width:7px; height:7px; border-radius:50%; background:#FFBF76; box-shadow:0 0 0 4px #FFBF7618; }
.hero-status[data-state="ready"]::before { background:#6BEDBC; box-shadow:0 0 0 4px #62EAB416; }
.hero-status[data-state="check"]::before { background:#A9BBCD; box-shadow:none; }
.hero-status[data-state="recording"]::before { background:#FF7580; }
.hero h2 { font-size:clamp(2rem, 3.3vw, 2.71rem); line-height:1.23; letter-spacing:-.036em; font-weight:650; margin:14px 0 9px; }
.hero-note { font-size:.94rem; line-height:1.6; color:#C6D0E4; letter-spacing:.015em; max-width:49%; }
.hero-actions { gap:18px; margin-top:24px; flex-wrap:wrap; max-width:50%; color:#C0CBE1; }
.cta { display:inline-flex; justify-content:center; align-items:center; gap:8px; padding:9px 22px; min-height:43px;
  border-radius:24px; background:white; color:#0E192F; font-weight:600; font-size:var(--text-body); }
.cta:hover:not(:disabled) { background:#EAF1FF; }
.cta:disabled { opacity:.68; }
.hero button:focus-visible { outline-color:#B1D5FF; }
.hero-footer, .shortcuts, .mode { display:flex; flex-wrap:wrap; align-items:center; gap:17px; }
.hero-footer {
  min-height:66px; padding:15px 34px; background:#ffffff08; box-shadow:inset 0 1px 0 #dde4ff1c;
  color:#D6DEEE; font-size:.794rem;
}
.shortcuts > span { display:inline-flex; align-items:center; flex-wrap:wrap; gap:7px; }
.shortcuts > span + span { border-inline-start:1px solid #fff2; padding-inline-start:17px; }
.keys { display:inline-flex; align-items:center; flex-wrap:wrap; gap:5px; }
.keys kbd { font-family:inherit; display:inline-flex; align-items:center; padding:2px 8px;
  min-height:26px; border:1px solid #fff2; box-shadow:0 1px 0 #fff2; border-radius:7px; background:#fff1;
  color:#F2F5FF; font-size:.75rem; font-weight:500; }
.mode { margin-left:auto; gap:9px; flex-wrap:nowrap; text-align:left; }
.mode:hover { color:white; }
.section-title { margin:28px 0 15px; font-size:1.06rem; font-weight:600; letter-spacing:-.02em; }
.home-actions { display:grid; grid-template-columns:repeat(4,minmax(0,1fr)); gap:14px; }
.home-actions button {
  display:flex; flex-direction:column; position:relative; padding:18px 19px 19px; text-align:left; border-radius:17px;
  border:1px solid var(--line); box-shadow:0 2px 6px #15274905; transition:background-color .12s;
}
.home-actions button:hover { border-color:var(--accent-line); background:var(--surface); }
.arrow { position:absolute; top:20px; right:18px; color:var(--muted); }
.home-actions h3 { font-weight:600; font-size:.94rem; letter-spacing:-.015em; margin-bottom:5px; }
.home-actions img { margin:-5px 0 11px -4px; }
.home-actions p, .personal, .personal-links { color:var(--muted); font-size:.79rem; }
.personal, .personal button, .personal-links button { display:flex; justify-content:space-between; align-items:center; gap:8px; }
.personal h2 { color:var(--ink); }
.personal button { margin-top:13px; }
.personal-links { display:grid; grid-template-columns:repeat(2,minmax(0,1fr)); gap:40px; }
.personal-links button { gap:16px; padding:15px 1px; border-top:1px solid var(--line); text-align:left; }
.personal-links svg:first-child { width:43px; height:43px; padding:11px; border-radius:14px; background:var(--surface); color:var(--ink); }
.personal-links svg:last-child { margin-left:auto; }
.personal-links strong { display:block; font-size:var(--text-body); font-weight:550; color:var(--ink); margin-bottom:4px; }
.personal-links button:hover strong, .personal button:hover { color:var(--accent); }
.resources { margin-top:12px; }
.resources summary { font-size:var(--text-aux); width:fit-content; }
.resources[open] summary { margin-bottom:16px; }
@container (max-width: 900px) {
  .hero-body { padding:24px 26px; }
  .hero-body::before { width:61%; }
  .hero-footer { padding:13px 24px; gap:12px; }
  .shortcuts { gap:11px; }
  .shortcuts > span + span { padding-inline-start:11px; }
  .home-actions { gap:10px; }
  .home-actions button { padding:16px 14px; }
  .personal-links { gap:24px; }
}
@container (max-width: 42rem) {
  .home-actions { grid-template-columns:repeat(2,minmax(0,1fr)); }
  .personal-links { grid-template-columns:1fr; gap:0; }
  .hero-body::before { width:58%; opacity:.54; }
  .hero-actions, .hero-note, .hero-status { max-width:80%; }
  .shortcuts > span + span { padding:0; border:0; }
}
@media (max-height:735px) {
  .hero-body { padding-block:21px; }
  .hero-actions { margin-top:18px; }
  .hero-footer { min-height:58px; }
  .section-title { margin:19px 0 12px; }
  .home-actions img { margin-bottom:7px; }
}
</style>
