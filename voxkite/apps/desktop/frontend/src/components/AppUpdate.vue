<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ExternalLink, RefreshCw } from 'lucide-vue-next'
import { appUpdates, useAppUpdate } from '@/services/appUpdate'
import { settingsMessages } from '@/locales/settings'
import logoUrl from '@/assets/voxkite_logo.svg'

const { locale } = useI18n()
const en = computed(() => locale.value === 'en')
const msg = computed(() => (en.value ? settingsMessages.en : settingsMessages['zh-CN']).about)
const { status, unreadable } = useAppUpdate()
const busy = ref('')
const error = ref('')
const checking = computed(() => busy.value === 'check' || status.value?.state === 'checking')
const disabled = computed(() => !!busy.value || !status.value?.configured || checking.value)
const architecture = computed(() => status.value?.arch === 'amd64' ? 'Intel' :
  status.value?.arch === 'arm64' ? 'Apple Silicon' : status.value?.arch)
const channel = computed(() => status.value?.channel === 'preview' ? (en.value ? 'Preview' : '预览版') :
  status.value?.channel === 'stable' ? (en.value ? 'Stable' : '正式版') : '')
const labels: Record<string, [string, string]> = {
  unconfigured: ['此版本未配置更新源，暂时无法检查更新。', 'No update source is configured for this build.'],
  idle: ['', ''],
  checking: ['正在检查更新…', 'Checking for updates…'],
  current: ['已是最新版本。', 'You’re up to date.'],
  offline: ['无法获取更新信息，请检查网络后重试。', 'Could not reach the update source. Check your connection.'],
  incompatible: ['此更新不适用于当前应用、渠道、芯片或系统。', 'This release is not compatible with your app, channel, chip or macOS version.'],
  invalid: ['更新公告未通过校验，未打开发布页。', 'The release notice could not be verified.'],
  expired: ['更新公告已过期或尚未生效，请检查系统时间。', 'This notice is expired or not yet valid. Check your clock.'],
  rollback: ['更新信息与已确认的版本冲突，已忽略。', 'Release information conflicts with a previously verified version.'],
  storage: ['无法验证本机更新记录，请检查存储空间与权限。', 'Check storage and permissions for local update records.']
}
const description = computed(() => {
  if (unreadable.value) return en.value ? 'Unable to read the update status.' : '无法读取应用更新状态。'
  if (!status.value) return msg.value.updateNote
  return labels[checking.value ? 'checking' : status.value.state]?.[en.value ? 1 : 0] ?? ''
})
const checked = computed(() => status.value?.checkedAt
  ? new Date(status.value.checkedAt).toLocaleString(en.value ? 'en-US' : 'zh-CN', { dateStyle:'short', timeStyle:'short' })
  : '')

async function run(action: 'check' | 'automatic' | 'open' | 'remind') {
  if (disabled.value || !status.value) return
  busy.value = action
  error.value = ''
  try {
    if (action === 'open') await appUpdates.open()
    else if (action === 'automatic') status.value = await appUpdates.automatic(!status.value.automatic)
    else status.value = await appUpdates[action]()
  } catch {
    error.value = en.value ? 'Action failed. Check the update status and try again.' : '操作未完成，请重新检查更新状态后再试。'
    try { status.value = await appUpdates.status() } catch { unreadable.value = true }
  } finally {
    busy.value = ''
  }
}
</script>

<template>
  <section class="v-card space-y-3 px-4 py-4 text-[var(--ink)]" data-testid="about-card">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div class="flex min-w-0 items-center gap-3">
        <img :src="logoUrl" alt="" class="h-10 w-10 shrink-0" />
        <div>
          <h2 class="v-text-title font-semibold">{{ msg.title }}</h2>
          <div class="v-text-aux text-[var(--muted)]" data-testid="app-version" :title="status?.commit">
            {{ msg.versionLabel }} {{ status?.version || (en ? 'Development' : '开发版') }}
            <span v-if="status?.build">({{ status.build }})</span>
            <span v-if="channel"> · {{ channel }}</span>
            <span v-if="architecture"> · {{ architecture }}</span>
          </div>
        </div>
      </div>
      <button type="button" class="v-btn v-btn-secondary settings-btn px-3 py-2 v-text-body" data-testid="app-check"
        :disabled="disabled" @click="run('check')">
        <RefreshCw :size="15" :class="{ 'animate-spin': checking }" aria-hidden="true" />
        {{ en ? 'Check for updates' : '检查更新' }}
      </button>
    </div>
    <div class="border-t border-[var(--line)] pt-3">
      <label class="flex items-center justify-between gap-3">
        <span class="v-text-body">{{ en ? 'Automatically check for updates' : '自动检查新版本' }}</span>
        <input class="v-switch settings-switch" type="checkbox" data-testid="app-auto" :checked="!!status?.automatic"
          :disabled="disabled" @change="run('automatic')" />
      </label>
      <p v-if="status?.configured" class="v-text-aux text-[var(--muted)]">
        {{ en ? 'Once a day while idle. Never downloads or replaces your app.' : '开启后每天空闲时检查一次，不自动下载或替换应用。' }}
      </p>
    </div>
    <div class="v-text-aux text-[var(--muted)]" aria-live="polite" role="status">
      <p v-if="description" data-testid="app-update-status">{{ description }}</p>
      <div v-if="status?.state === 'available' && status.release && !checking" class="rounded-xl bg-[var(--accent-light)] p-3">
        <strong class="text-[var(--ink)]">{{ en ? 'New version' : '发现新版本' }} {{ status.release.version }}
          ({{ status.release.build }}) · {{ (status.release.download_bytes / 1048576).toFixed(1) }} MB</strong>
        <p data-testid="app-notes" class="my-2 whitespace-pre-wrap break-words">{{ status.release.notes }}</p>
        <div class="flex items-center gap-3">
          <button v-if="status.canOpen" type="button" data-testid="app-release-page" class="v-btn v-btn-primary px-3 py-1.5"
            :disabled="disabled" @click="run('open')"><ExternalLink :size="14" aria-hidden="true" />
            {{ en ? 'View official release page' : '查看官方发布页' }}
          </button>
          <button v-if="status.notify" type="button" data-testid="app-remind" :disabled="disabled" @click="run('remind')">
            {{ en ? 'Remind me later' : '稍后提醒' }}
          </button>
        </div>
      </div>
      <p v-if="checked" class="mt-1">{{ en ? 'Last verified: ' : '上次验证：' }}{{ checked }}</p>
      <p v-if="error" role="alert" class="text-[var(--danger)]">{{ error }}</p>
    </div>
    <p class="v-text-aux text-[var(--muted)]">{{ msg.licenseNote }}</p>
  </section>
</template>
