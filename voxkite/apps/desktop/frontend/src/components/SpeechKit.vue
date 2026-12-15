<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Download, Mic } from 'lucide-vue-next'
import DownloadMeter from './DownloadMeter.vue'
import type { CatalogModelItem, ModelProgressEvent } from '@/types/onboarding'

const props = defineProps<{
  items: CatalogModelItem[]
  progress?: ModelProgressEvent
  error?: string
  busy?: boolean
}>()
const emit = defineEmits<{ install: []; cancel: [] }>()
const { locale } = useI18n()
const en = computed(() => locale.value === 'en')
const accepted = ref(false)
const kit = computed(() => props.items.filter(m => m.supportsKit && m.recommended && m.verification === 'verified'))
const missing = computed(() => kit.value.filter(m => !/^(ready|loaded|installed|verified)$/i.test(m.state)))
const current = computed(() => props.progress ?? kit.value.find(m => m.kitProgress)?.kitProgress)
const running = computed(() => ['queued','verifying','downloading'].includes(current.value?.stage ?? ''))
const show = computed(() => kit.value.length === 2 && kit.value.every(m => m.canDownload) && (running.value || missing.value.length > 0))
const sum = computed(() => missing.value.reduce((n, m) => n + m.archiveSizeBytes, 0))
const disk = computed(() => missing.value.reduce((n, m) => n + (m.installBytes || 0), 0))
const mib = (bytes: number) => (bytes / 1048576).toFixed(1) + ' MiB'
watch(() => kit.value.map(m => [m.id, m.version, m.sha256, m.license, m.licenseUrl].join(':')).join('|'), () => {
  accepted.value = false
})
</script>

<template>
  <section v-if="show" class="v-card space-y-2 p-3 text-xs" data-testid="speech-kit">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div class="flex items-center gap-2">
        <Mic :size="16" class="text-[var(--accent)]" aria-hidden="true"/>
        <strong class="text-sm">{{ en ? 'Set up voice input' : '准备语音输入' }}</strong>
        <span v-if="!running" class="text-[var(--muted)]">
          {{ en ? 'Download' : '需下载' }} {{ mib(sum) }}
          <template v-if="disk"> · {{ en ? 'On disk' : '安装后占用' }} {{ mib(disk) }}</template>
        </span>
      </div>
      <button v-if="!running" type="button" class="v-btn v-btn-primary px-3 py-1.5 text-xs"
        data-testid="kit-install" :disabled="!accepted || busy" @click="emit('install')">
        <Download :size="14" aria-hidden="true"/>
        {{ current?.stage === 'failed' ? (en ? 'Retry missing files' : '重试未完成项') : (en ? 'Download & install' : '下载并安装') }}
      </button>
      <button v-else-if="current?.cancelable !== false" type="button" class="v-btn v-btn-secondary px-2 py-1 text-xs"
        data-testid="kit-cancel" :disabled="busy" @click="emit('cancel')">
        {{ en ? 'Cancel' : '取消下载' }}
      </button>
    </div>
    <template v-if="running">
      <p role="status" class="text-[var(--muted)]">
        {{ current?.stage === 'queued' ? (en ? 'Queued' : '排队中') :
          current?.stage === 'verifying' ? (en ? 'Checking and installing…' : '正在校验并安装…') :
          (en ? 'Downloading. It’s OK to leave this page.' : '下载中，可以离开此页。') }}
      </p>
      <DownloadMeter :progress="current"/>
    </template>
    <template v-else>
      <div class="flex flex-wrap items-center gap-2 text-[var(--muted)]">
        <label class="flex items-center gap-1.5">
          <input v-model="accepted" type="checkbox" data-testid="kit-license"/>
          {{ en ? 'I agree to the model licenses:' : '我已阅读并同意模型许可：' }}
        </label>
        <template v-for="item in kit" :key="item.id">
          <a v-if="item.licenseUrl?.startsWith('https://')" :href="item.licenseUrl" :title="item.license"
             target="_blank" rel="noopener noreferrer" class="text-[var(--accent)] underline">
            {{ item.task === 'asr' ? 'SenseVoice' : 'Silero VAD' }}
          </a>
          <span v-else>{{ item.license }}</span>
        </template>
        <span v-if="kit.some(m => m.commercialWarning)" class="text-[var(--warn)]">
          {{ en ? 'Commercial use of SenseVoice is unconfirmed.' : 'SenseVoice 商用许可尚未确认。' }}
        </span>
      </div>
      <p v-if="current?.stage === 'cancelled'" role="status">{{ en ? 'Canceled. Installed components were kept.' : '已取消，已安装的组件已保留。' }}</p>
    </template>
    <p v-if="error || current?.error" role="alert" class="text-[var(--danger)]">{{ error || current?.error?.message }}</p>
  </section>
</template>
