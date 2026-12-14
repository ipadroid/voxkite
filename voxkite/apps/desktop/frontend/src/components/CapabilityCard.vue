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
  <button
    type="button"
    class="v-card flex min-w-0 items-start gap-2.5 p-2.5 text-left transition-colors hover:border-[var(--accent-line)] hover:bg-[var(--side)] cursor-pointer"
    :aria-label="`${props.actionLabel}：${props.title}`"
    @click="emit('select')"
  >
    <component :is="icon" class="mt-0.5 h-4 w-4 shrink-0 text-[var(--accent)]" aria-hidden="true" />
    <div class="min-w-0 flex-1">
      <span class="block v-text-body font-semibold text-[var(--ink)]">{{ title }}</span>
      <span class="block v-text-aux text-[var(--muted)]">{{ description }}</span>
    </div>
    <span class="flex shrink-0 flex-wrap items-center justify-end gap-1">
      <StatusIndicator :status="status" />
      <ArrowRight class="h-3.5 w-3.5 text-[var(--accent)]" aria-hidden="true" />
    </span>
  </button>
</template>
