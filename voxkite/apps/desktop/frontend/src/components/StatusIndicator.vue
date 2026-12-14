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
      return 'bg-[#ECFDF5] text-[#137C54]'
    case 'connecting':
    case 'reconnecting':
    case 'loading':
    case 'busy':
      return 'bg-[#FEF3C7] text-[#A45B10]'
    case 'error':
    case 'incompatible':
      return 'bg-[#FEF2F2] text-[#B54242]'
    default:
      return 'bg-[#F1F5F9] text-[#677582]'
  }
})

const dotClass = computed(() => {
  switch (props.status) {
    case 'connected':
    case 'available':
      return 'bg-[#137C54]'
    case 'connecting':
    case 'reconnecting':
    case 'loading':
    case 'busy':
      return 'bg-[#A45B10]'
    case 'error':
    case 'incompatible':
      return 'bg-[#B54242]'
    default:
      return 'bg-[#677582]'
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
