<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { ModelProgressEvent } from '@/types/onboarding'

const props = defineProps<{ progress?: ModelProgressEvent; compact?: boolean }>()
const { locale } = useI18n()
const ratio = computed(() => {
  const p = props.progress
  if (!p || p.bytesTotal <= 0) return null
  return Math.min(100, Math.floor(100 * p.bytesDone / p.bytesTotal))
})
const mib = (bytes: number) => (bytes / 1048576).toFixed(1)
</script>

<template>
  <span class="flex items-center gap-2 text-xs tabular-nums" :class="compact ? 'w-24' : 'mt-2'">
    <progress
      :value="ratio ?? undefined"
      max="100"
      :aria-label="locale === 'en' ? 'Download progress' : '下载进度'"
      class="h-1.5 min-w-0 flex-1 rounded-full"
    />
    <span v-if="ratio !== null && progress">
      <template v-if="!compact && progress.bytesTotal >= 1048576">
        {{ mib(progress.bytesDone) }} / {{ mib(progress.bytesTotal) }} MiB ·
      </template>{{ ratio }}%
    </span>
  </span>
</template>

<style scoped>
progress { accent-color: var(--accent); }
</style>
