<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  Mic,
  Volume2,
  Sparkles,
  Share2,
  Keyboard,
  Server,
  ChevronRight
} from 'lucide-vue-next'
import PageHeader from '@/components/PageHeader.vue'
import CapabilityCard from '@/components/CapabilityCard.vue'
import StatusIndicator from '@/components/StatusIndicator.vue'
import { useRuntimeStore } from '@/stores/runtime'
import { useDictationStore, formatHotkeyLabel } from '@/stores/dictation'
import { usePreferenceStore } from '@/stores/preferences'
import { useProfileStore } from '@/stores/profiles'
import type { PermissionKind } from '@/types/preferences'

const { t, locale } = useI18n()
const router = useRouter()
const store = useRuntimeStore()
const dictationStore = useDictationStore()
const preferenceStore = usePreferenceStore()
const profileStore = useProfileStore()

onMounted(() => {
  void dictationStore.loadConfig()
  void profileStore.probeActiveTarget()
})

const enabledShortcutLines = computed(() => {
  const lines: string[] = []
  const hk = dictationStore.hotkey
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

const missingPermissions = computed<Array<{ kind: PermissionKind }>>(() => {
  const perms = dictationStore.permissions ?? preferenceStore.permissions
  if (!perms) return []
  const out: Array<{ kind: PermissionKind }> = []
  if (!perms.microphone.granted) out.push({ kind: 'microphone' })
  if (!perms.accessibility.granted) out.push({ kind: 'accessibility' })
  if (!perms.inputMonitoring.granted) out.push({ kind: 'input_monitoring' })
  return out
})

async function openFirstMissingPermission() {
  const first = missingPermissions.value[0]
  if (first) {
    await preferenceStore.openPermissionSettings(first.kind)
  }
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
    <PageHeader :title="t('home.title')" :subtitle="t('home.subtitle')">
      <template #actions>
        <button
          type="button"
          class="v-btn v-btn-secondary"
          @click="store.openServiceDialog()"
        >
          <Server class="h-4 w-4" aria-hidden="true" />
          <span>{{ t('home.serviceManageBtn') }}</span>
        </button>
      </template>
    </PageHeader>

    <!-- Hero 听写引导卡 -->
    <section class="v-card flex flex-wrap items-center justify-between gap-6 p-6">
      <div class="max-w-[540px]">
        <div class="text-xs font-semibold text-[var(--accent)]">
          {{ t('home.heroBadge') }}
        </div>
        <h2 class="mt-1.5 text-2xl font-bold leading-snug text-[var(--ink)]">
          {{ t('home.heroTitle') }}
        </h2>
        <p class="mt-2 text-sm text-[var(--muted)]">
          {{ t('home.heroDesc') }}
        </p>
        <div class="mt-5 flex flex-wrap items-center gap-3">
          <button
            v-if="missingPermissions.length > 0"
            type="button"
            class="v-btn v-btn-primary"
            data-testid="home-primary-action"
            @click="openFirstMissingPermission"
          >
            <Mic class="h-4 w-4" aria-hidden="true" />
            <span>{{ t('home.heroPermissionBtn') }}</span>
          </button>
          <button
            v-else
            type="button"
            class="v-btn v-btn-primary"
            data-testid="home-primary-action"
            @click="go('/dictation?tab=general&focus=try')"
          >
            <Mic class="h-4 w-4" aria-hidden="true" />
            <span>{{ t('home.heroStartBtn') }}</span>
          </button>
          <button
            type="button"
            class="v-btn v-btn-secondary"
            data-testid="home-hotkey-action"
            @click="go('/dictation?tab=general&focus=shortcut')"
          >
            <Keyboard class="h-4 w-4" aria-hidden="true" />
            <span>{{ t('home.heroHotkeyBtn') }}</span>
          </button>
        </div>
        <p class="mt-3 text-sm text-[var(--ink)]" data-testid="home-shortcut-summary">
          <template v-if="enabledShortcutLines.length">
            <span v-for="(line, idx) in enabledShortcutLines" :key="idx" class="mr-3">
              {{ line }}
            </span>
          </template>
          <span v-else class="text-[var(--muted)]">{{ t('home.heroNoShortcut') }}</span>
        </p>
        <p class="mt-1.5 text-xs text-[var(--muted)]" data-testid="home-current-mode">
          {{ currentModeText }}
        </p>
      </div>

      <!-- 轻量静态声波装饰 -->
      <div class="hidden sm:flex items-center gap-1 pr-2" aria-hidden="true">
        <span
          v-for="(h, idx) in [18, 36, 22, 48, 30, 56, 26, 44, 62, 34, 52, 24, 42, 20, 32, 14]"
          :key="idx"
          class="w-[3px] rounded-full bg-[var(--accent)]/80"
          :style="{ height: `${h}px` }"
        />
      </div>
    </section>

    <!-- AI 能力四卡 -->
    <section class="mt-6">
      <div class="mb-3 flex items-center justify-between">
        <h2 class="text-sm font-semibold text-[var(--ink)]">{{ t('home.capabilitiesTitle') }}</h2>
        <span class="text-xs text-[var(--muted)]">{{ t('home.capabilitiesHint') }}</span>
      </div>
      <div class="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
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
    <section class="mt-6 grid grid-cols-1 gap-4 lg:grid-cols-12">
      <div class="v-card flex flex-col justify-between p-5 lg:col-span-7">
        <div>
          <div class="flex items-center justify-between">
            <h2 class="text-sm font-semibold text-[var(--ink)]">{{ t('home.serviceCardTitle') }}</h2>
            <StatusIndicator :status="store.snapshot.connState" />
          </div>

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
        </div>

        <div class="mt-5 flex flex-wrap items-center justify-between gap-2 border-t border-[var(--line)] pt-3.5">
          <span class="text-xs text-[var(--muted)]">{{ serviceSummaryText }}</span>
          <time
            v-if="collectedAtDisplay"
            class="text-xs tabular-nums text-[var(--muted)]"
            data-testid="metric-collected-at"
            :datetime="store.snapshot.resources.collectedAt"
            :title="store.snapshot.resources.collectedAt"
          >
            {{ collectedAtDisplay }}
          </time>
          <button
            type="button"
            class="v-btn v-btn-secondary py-1.5 text-xs"
            @click="store.openServiceDialog()"
          >
            <ChevronRight class="h-3.5 w-3.5" aria-hidden="true" />
            <span>{{ t('home.viewServiceBtn') }}</span>
          </button>
        </div>
      </div>

      <div class="v-card p-5 lg:col-span-5">
        <h2 class="text-sm font-semibold text-[var(--ink)]">{{ t('home.quickActionsTitle') }}</h2>
        <div class="mt-3 divide-y divide-[var(--line)]">
          <div class="flex items-center justify-between gap-3 py-2.5">
            <div>
              <div class="text-sm font-medium text-[var(--ink)]">{{ t('home.quickTranscribeTitle') }}</div>
              <div class="text-xs text-[var(--muted)]">{{ t('home.quickTranscribeDesc') }}</div>
            </div>
            <button type="button" class="v-btn v-btn-secondary px-3 py-1 text-xs" @click="go('/asr')">
              {{ t('home.btnOpen') }}
            </button>
          </div>
          <div class="flex items-center justify-between gap-3 py-2.5">
            <div>
              <div class="text-sm font-medium text-[var(--ink)]">{{ t('home.quickDictTitle') }}</div>
              <div class="text-xs text-[var(--muted)]">{{ t('home.quickDictDesc') }}</div>
            </div>
            <button type="button" class="v-btn v-btn-secondary px-3 py-1 text-xs" @click="go('/dictation')">
              {{ t('home.btnManage') }}
            </button>
          </div>
          <div class="flex items-center justify-between gap-3 py-2.5">
            <div>
              <div class="text-sm font-medium text-[var(--ink)]">{{ t('home.quickDevTitle') }}</div>
              <div class="text-xs text-[var(--muted)]">{{ t('home.quickDevDesc') }}</div>
            </div>
            <button type="button" class="v-btn v-btn-secondary px-3 py-1 text-xs" @click="go('/developer')">
              {{ t('home.btnView') }}
            </button>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>
