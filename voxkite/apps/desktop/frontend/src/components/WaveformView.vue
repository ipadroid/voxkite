<script setup lang="ts">
import { computed } from 'vue'

const props = defineProps<{
  bars: number[]
  elapsedSeconds: number
  active: boolean
  statusText: string
}>()

const formattedDuration = computed(() => {
  const mins = Math.floor(props.elapsedSeconds / 60)
  const secs = props.elapsedSeconds % 60
  return `${String(mins).padStart(2, '0')}:${String(secs).padStart(2, '0')}`
})

const displayBars = computed(() => {
  if (props.bars && props.bars.length > 0) {
    return props.bars
  }
  return Array.from({ length: 24 }, () => 0)
})
</script>

<template>
  <div class="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
    <span class="font-mono v-text-body font-semibold tabular-nums" :class="active ? 'text-[var(--danger)]' : 'text-[var(--muted)]'">
      {{ formattedDuration }}
    </span>
    <span class="flex h-6 w-24 items-center gap-[2px]" aria-hidden="true">
      <span
        v-for="(val, idx) in displayBars"
        :key="idx"
        class="min-w-0 flex-1 rounded-full motion-safe:transition-all motion-safe:duration-75"
        :class="active ? 'bg-[var(--accent)]' : 'bg-[var(--wave-idle)]'"
        :style="{ height: `${Math.max(2, Math.min(22, Math.round(val * 22)))}px` }"
      />
    </span>
    <span class="v-text-aux text-[var(--muted)]">{{ statusText }}</span>
  </div>
</template>
