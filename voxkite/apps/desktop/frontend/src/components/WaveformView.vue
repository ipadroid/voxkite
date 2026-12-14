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
  <div class="flex flex-col items-center justify-center py-4">
    <div class="flex h-16 items-center justify-center gap-1.5" aria-label="实时音频波形">
      <div
        v-for="(val, idx) in displayBars"
        :key="idx"
        class="w-1.5 rounded-full transition-all duration-75"
        :class="active ? 'bg-[var(--accent)]' : 'bg-[#CBD5E1]'"
        :style="{ height: `${Math.max(8, Math.round(val * 56))}px` }"
      />
    </div>

    <div class="mt-4 text-3xl font-bold leading-none tracking-tight text-[var(--ink)] tabular-nums">
      {{ formattedDuration }}
    </div>
    <p class="mt-2 text-xs text-[var(--muted)]">
      {{ statusText }}
    </p>
  </div>
</template>
