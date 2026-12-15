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
  <div class="levels">
    <span class="tabular-nums duration" :class="{ active }">{{ formattedDuration }}</span>
    <span role="status" :class="active ? 'sr-only' : 'v-text-aux text-[var(--muted)]'">{{ statusText }}</span>
    <span class="meter" aria-hidden="true">
      <span v-for="(val, idx) in displayBars" :key="idx"
        :style="{ height: active ? Math.max(2, Math.min(38, Math.round(val * 38))) + 'px' : '2px' }"/>
    </span>
  </div>
</template>
<style scoped>
.levels { display:flex; flex-wrap:wrap; flex:1 1 13rem; gap:16px; align-items:center; }
.duration { font-size:1.26rem; font-weight:520; letter-spacing:-.03em; }
.active:before { content:''; display:inline-block; width:8px; height:8px; border-radius:50%; margin:0 11px 3px 3px;
  background:#e64358; box-shadow:0 0 0 4px #f4435819; }
.meter { display:flex; flex:1; gap:3px; align-items:center; min-height:38px; }
.meter span { border-radius:4px; background:var(--line-strong); flex:1; min-width:0; }
.active ~ .meter span { background:var(--accent); }
</style>
