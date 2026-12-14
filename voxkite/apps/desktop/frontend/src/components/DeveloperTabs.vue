<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { nextTick, ref } from 'vue'
import type { DeveloperTabId } from '@/types/developer'

export interface DeveloperTabItem {
  id: DeveloperTabId
  label: string
}

const props = defineProps<{
  modelValue: DeveloperTabId
  tabs: DeveloperTabItem[]
}>()

const emit = defineEmits<{
  'update:modelValue': [value: DeveloperTabId]
}>()

const { locale } = useI18n()
const tabRefs = ref<Array<HTMLElement | null>>([])

function selectTab(index: number) {
  const target = props.tabs[index]
  if (!target) return
  emit('update:modelValue', target.id)
  void nextTick(() => {
    tabRefs.value[index]?.focus()
  })
}

function handleKeydown(event: KeyboardEvent, index: number) {
  if (props.tabs.length === 0) return
  if (event.key === 'ArrowRight') {
    event.preventDefault()
    selectTab((index + 1) % props.tabs.length)
  } else if (event.key === 'ArrowLeft') {
    event.preventDefault()
    selectTab((index - 1 + props.tabs.length) % props.tabs.length)
  } else if (event.key === 'Home') {
    event.preventDefault()
    selectTab(0)
  } else if (event.key === 'End') {
    event.preventDefault()
    selectTab(props.tabs.length - 1)
  }
}
</script>

<template>
  <div
    role="tablist"
    :aria-label="locale.startsWith('en') ? 'Developer sections' : '开发者中心分页'"
    class="inline-flex flex-wrap items-center gap-1 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--side)] p-1"
  >
    <button
      v-for="(tab, idx) in tabs"
      :key="tab.id"
      :ref="(el) => { tabRefs[idx] = el as HTMLElement | null }"
      type="button"
      role="tab"
      :data-testid="`dev-tab-${tab.id}`"
      :aria-selected="modelValue === tab.id"
      :tabindex="modelValue === tab.id ? 0 : -1"
      class="rounded-[6px] px-3 py-1.5 text-sm font-medium transition-colors"
      :class="
        modelValue === tab.id
          ? 'bg-[var(--accent-light)] text-[var(--accent)]'
          : 'text-[var(--muted)] hover:text-[var(--ink)]'
      "
      @click="emit('update:modelValue', tab.id)"
      @keydown="handleKeydown($event, idx)"
    >
      {{ tab.label }}
    </button>
  </div>
</template>
