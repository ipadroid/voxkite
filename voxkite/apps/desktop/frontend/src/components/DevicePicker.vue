<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { RefreshCw, Mic, ShieldAlert, Volume2 } from 'lucide-vue-next'
import type { AudioDevice, AudioLevelEvent, PermissionStatus } from '@/types/speech'

const { locale } = useI18n()
const en = computed(() => locale.value === 'en')

defineProps<{
  devices: AudioDevice[]
  selectedDeviceId: string
  loading: boolean
  permission: PermissionStatus
  micTesting: boolean
  level: AudioLevelEvent
  disabled?: boolean
}>()

const emit = defineEmits<{
  (e: 'select', id: string): void
  (e: 'refresh'): void
  (e: 'toggle-test'): void
}>()

function levelPercent(db: number): number {
  const clamped = Math.max(-60, Math.min(0, db))
  return Math.round(((clamped + 60) / 60) * 100)
}
</script>

<template>
  <div class="space-y-3">
    <div class="device">
      <div class="mb-1.5 flex items-center justify-between">
        <label class="text-xs font-medium text-[var(--muted)]">{{ en ? 'Input device' : '麦克风' }}</label>
        <div class="flex items-center gap-2">
          <span
            v-if="permission.microphone === 'denied'"
            class="inline-flex items-center gap-1 rounded-full bg-[var(--danger-light)] px-2 py-0.5 text-xs font-medium text-[var(--danger)]"
          >
            <ShieldAlert class="h-3 w-3" />
            {{ en ? 'Microphone access needed' : '未允许' }}
          </span>
          <span
            v-else-if="permission.microphone === 'granted'"
            class="inline-flex items-center gap-1 rounded-full bg-[var(--green-light)] px-2 py-0.5 text-xs font-medium text-[var(--green)]"
          >
            <Mic class="h-3 w-3" />
            {{ en ? 'Access granted' : '已允许' }}
          </span>
          <button
            type="button"
            class="text-xs text-[var(--muted)] hover:text-[var(--ink)] inline-flex items-center gap-1"
            :disabled="loading || disabled"
            @click="emit('refresh')"
          >
            <RefreshCw class="h-3.5 w-3.5" :class="{ 'animate-spin': loading }" />
            {{ en ? 'Refresh' : '刷新' }}
          </button>
        </div>
      </div>

      <div class="flex items-center gap-2">
        <select
          :value="selectedDeviceId"
          :disabled="disabled || loading"
          :aria-label="en ? 'Input device' : '麦克风'"
          class="min-w-0 flex-1 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm text-[var(--ink)]"
          @change="emit('select', ($event.target as HTMLSelectElement).value)"
        >
          <option value="">{{ en ? 'System default input' : '系统默认麦克风' }}</option>
          <option v-for="dev in devices" :key="dev.id" :value="dev.id">
            {{ dev.name }}{{ dev.isDefault ? (en ? ' (default)' : '（默认）') : '' }}
          </option>
        </select>

        <button
          type="button"
          class="v-btn v-btn-secondary whitespace-nowrap"
          data-testid="test-microphone"
          :disabled="disabled || !micTesting && permission.microphone === 'denied'"
          @click="emit('toggle-test')"
        >
          <Volume2 class="h-4 w-4" />
          {{ micTesting ? (en ? 'Stop test' : '结束测试') : (en ? 'Test mic' : '测试麦克风') }}
        </button>
      </div>
    </div>

    <div v-if="micTesting">
      <div class="mb-1 flex items-center justify-between text-xs">
        <span class="text-[var(--muted)]">{{ en ? 'Input level' : '输入电平' }}</span>
        <span class="tabular-nums text-[var(--muted)]">{{ Math.round(level.db) }} dB</span>
      </div>
      <div class="h-1.5 w-full overflow-hidden rounded-full bg-[var(--side)]">
        <div
          class="h-full rounded-full bg-[var(--accent)] transition-all duration-75"
          :style="{ width: `${levelPercent(level.db)}%` }"
        />
      </div>
      <p v-if="level.overflowCount > 0" class="mt-1 text-xs text-[var(--warn)]">
        <template v-if="en">Audio buffer overflows: {{ level.overflowCount }} ({{ level.droppedBytes }} bytes dropped)</template>
        <template v-else>检测到音频缓冲溢出 {{ level.overflowCount }} 次（已丢弃 {{ level.droppedBytes }} 字节）</template>
      </p>
    </div>
  </div>
</template>

<style scoped>
.device { display:flex; gap:16px; flex-wrap:wrap; align-items:center; justify-content:space-between; }
.device > div { gap:18px; margin:0; }
.device label { color:var(--ink); font-size:var(--text-body); }
.device button { flex-shrink:0; }
.device select { max-width:18rem; }
</style>
