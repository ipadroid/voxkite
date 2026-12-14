<script setup lang="ts">
import type { Component } from 'vue'
import { ArrowRight } from 'lucide-vue-next'
import StatusIndicator from './StatusIndicator.vue'
import type { CapabilityStatus } from '@/types/runtime'

const props = defineProps<{
  title: string
  description: string
  status: CapabilityStatus
  actionLabel: string
  icon: Component
}>()

const emit = defineEmits<{
  select: []
}>()
</script>

<template>
  <div
    class="v-card flex flex-col justify-between p-4 transition-colors hover:border-[#C8D2DC]"
  >
    <div>
      <div class="flex items-center justify-between gap-2">
        <div class="flex h-9 w-9 items-center justify-center rounded-lg bg-[var(--accent-light)] text-[var(--accent)]">
          <component :is="icon" class="h-4.5 w-4.5" aria-hidden="true" />
        </div>
        <StatusIndicator :status="status" />
      </div>
      <h3 class="mt-3.5 text-base font-semibold text-[var(--ink)]">
        {{ title }}
      </h3>
      <p class="mt-1 text-xs text-[var(--muted)]">
        {{ description }}
      </p>
    </div>
    <div class="mt-4 border-t border-[var(--line)] pt-2.5">
      <button
        type="button"
        class="flex w-full items-center justify-between text-xs font-medium text-[var(--accent)] hover:underline cursor-pointer"
        :aria-label="`${props.actionLabel}：${props.title}`"
        @click="emit('select')"
      >
        <span>{{ actionLabel }}</span>
        <ArrowRight class="h-3.5 w-3.5" aria-hidden="true" />
      </button>
    </div>
  </div>
</template>
