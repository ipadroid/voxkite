<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{
  status: string
}>()

const { t } = useI18n()

const toneClass = computed(() => {
  switch (props.status) {
    case 'connected':
    case 'available':
      return 'bg-[var(--green-light)] text-[var(--green)]'
    case 'connecting':
    case 'reconnecting':
    case 'loading':
    case 'busy':
      return 'bg-[var(--warn-light)] text-[var(--warn)]'
    case 'error':
    case 'incompatible':
      return 'bg-[var(--danger-light)] text-[var(--danger)]'
    default:
      return 'bg-[var(--side)] text-[var(--muted)]'
  }
})

const dotClass = computed(() => {
  switch (props.status) {
    case 'connected':
    case 'available':
      return 'bg-[var(--green)]'
    case 'connecting':
    case 'reconnecting':
    case 'loading':
    case 'busy':
      return 'bg-[var(--warn)]'
    case 'error':
    case 'incompatible':
      return 'bg-[var(--danger)]'
    default:
      return 'bg-[var(--muted)]'
  }
})

const label = computed(() => t(`status.${props.status}`, props.status))
</script>

<template>
  <span
    class="inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-xs font-medium"
    :class="toneClass"
    role="status"
    :aria-label="label"
  >
    <span class="h-1.5 w-1.5 rounded-full" :class="dotClass" aria-hidden="true" />
    <span>{{ label }}</span>
  </span>
</template>
