<script setup lang="ts">
import { RefreshCw, Mic, ShieldAlert, Volume2 } from 'lucide-vue-next'
import type { AudioDevice, AudioLevelEvent, PermissionStatus } from '@/types/speech'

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
    <div>
      <div class="mb-1.5 flex items-center justify-between">
        <label class="text-xs font-medium text-[var(--muted)]">输入设备</label>
        <div class="flex items-center gap-2">
          <span
            v-if="permission.microphone === 'denied'"
            class="inline-flex items-center gap-1 rounded-full bg-[var(--danger-light)] px-2 py-0.5 text-xs font-medium text-[var(--danger)]"
          >
            <ShieldAlert class="h-3 w-3" />
            麦克风未授权
          </span>
          <span
            v-else-if="permission.microphone === 'granted'"
            class="inline-flex items-center gap-1 rounded-full bg-[var(--green-light)] px-2 py-0.5 text-xs font-medium text-[var(--green)]"
          >
            <Mic class="h-3 w-3" />
            权限正常
          </span>
          <button
            type="button"
            class="text-xs text-[var(--muted)] hover:text-[var(--ink)] inline-flex items-center gap-1"
            :disabled="loading || disabled"
            @click="emit('refresh')"
          >
            <RefreshCw class="h-3.5 w-3.5" :class="{ 'animate-spin': loading }" />
            刷新
          </button>
        </div>
      </div>

      <div class="flex items-center gap-2">
        <select
          :value="selectedDeviceId"
          :disabled="disabled || loading"
          class="flex-1 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm text-[var(--ink)]"
          @change="emit('select', ($event.target as HTMLSelectElement).value)"
        >
          <option value="">系统默认输入设备</option>
          <option v-for="dev in devices" :key="dev.id" :value="dev.id">
            {{ dev.name }}{{ dev.isDefault ? '（默认）' : '' }}
          </option>
        </select>

        <button
          type="button"
          class="v-btn v-btn-secondary whitespace-nowrap"
          :disabled="disabled || permission.microphone === 'denied'"
          @click="emit('toggle-test')"
        >
          <Volume2 class="h-4 w-4" />
          {{ micTesting ? '停止试音' : '试音' }}
        </button>
      </div>
    </div>

    <div>
      <div class="mb-1 flex items-center justify-between text-xs">
        <span class="text-[var(--muted)]">输入电平</span>
        <span class="tabular-nums text-[var(--muted)]">{{ Math.round(level.db) }} dB</span>
      </div>
      <div class="h-1.5 w-full overflow-hidden rounded-full bg-[var(--side)]">
        <div
          class="h-full rounded-full bg-[var(--accent)] transition-all duration-75"
          :style="{ width: `${levelPercent(level.db)}%` }"
        />
      </div>
      <p v-if="level.overflowCount > 0" class="mt-1 text-xs text-[var(--warn)]">
        检测到音频缓冲溢出 {{ level.overflowCount }} 次（已丢弃 {{ level.droppedBytes }} 字节）
      </p>
    </div>
  </div>
</template>
